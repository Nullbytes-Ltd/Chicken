// Package remote transports one bounded compilation per authenticated request.
package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

const endpoint = "/v1/compile"
const discovery = "/v1/capabilities"

type Identity struct{ CA, Cert, Key string }

func (id Identity) config(server bool) (*tls.Config, error) {
	if id.CA == "" || id.Cert == "" || id.Key == "" {
		return nil, errors.New("remote builds require -ca, -cert and -key")
	}
	b, err := os.ReadFile(id.CA)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(b) {
		return nil, errors.New("no CA certificate found")
	}
	cert, err := tls.LoadX509KeyPair(id.Cert, id.Key)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	if server {
		cfg.ClientCAs = roots
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	} else {
		cfg.RootCAs = roots
	}
	return cfg, nil
}

type Runner func(context.Context, job.Job) job.Result

// Keep the legacy JSON path bounded exactly as before. Streamed requests
// have a known length and one small metadata block. Never accept encoded
// or chunked streams with an unknown cost.
func readCompileRequest(r *http.Request, local bool) (job.Request, int) {
	var req job.Request
	if r.Header.Get("Content-Encoding") != "" {
		return req, http.StatusUnsupportedMediaType
	}
	media := r.Header.Get("Content-Type")
	if media == job.StreamType || media == job.FilterType {
		if r.ContentLength <= 0 || len(r.TransferEncoding) != 0 {
			return req, http.StatusLengthRequired
		}
		var err error
		req, err = job.ReadFrame(r.Body, r.ContentLength)
		if err != nil || job.BinaryFilter(req.Job.Kind) != (media == job.FilterType) || local && (req.Image != "" || req.Offer != "") {
			return req, http.StatusBadRequest
		}
		return req, 0
	}
	b, err := job.Read(r.Body, job.MaxWire)
	if err != nil {
		return req, http.StatusRequestEntityTooLarge
	}
	// File bytes are base64. Bound array entries before JSON decoding.
	var dst any = &req
	if local {
		dst = &req.Job
	}
	if bytes.Count(b, []byte(",")) > 3*job.MaxFiles+16 || job.Decode(b, dst) != nil || req.Job.Validate(false) != nil {
		return req, http.StatusBadRequest
	}
	return req, 0
}

func handler(offer job.Capabilities, policy pool.Policy, run Runner) http.Handler {
	active := make(chan struct{}, policy.Slots)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			http.Error(w, "client certificate required", http.StatusUnauthorized)
			return
		}
		// Check the local owner's current consent before advertising an offer
		// or reading a request, even between ticks of the revocation watcher.
		if policy.Validate() != nil || offer.CheckFor(policy.Mode, offer.Image, "") != nil {
			http.Error(w, "worker unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.Method == "GET" && r.URL.Path == discovery && r.URL.RawQuery == "" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(offer)
			return
		}
		if r.Method != "POST" || r.URL.Path != endpoint || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		default:
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		req, status := readCompileRequest(r, false)
		if status != 0 {
			http.Error(w, "invalid compile request", status)
			return
		}
		if req.Offer != offer.Digest() || offer.CheckFor(policy.Mode, req.Image, req.Job.Kind) != nil {
			http.Error(w, "toolchain mismatch", http.StatusConflict)
			return
		}
		if job.BinaryFilter(req.Job.Kind) {
			if max(req.Job.Size(), req.Job.OutputLimit()) > offer.MaxFilter || policy.CheckStream(req.Job) != nil {
				http.Error(w, "filter exceeds slot budget", http.StatusRequestEntityTooLarge)
				return
			}
			job.WriteFilterResult(w, run(r.Context(), req.Job), req.Job.OutputLimit())
			return
		}
		if req.Job.Streamed() && req.Job.Size() > min(offer.MaxPreprocessed, policy.PreprocessedLimit()) {
			http.Error(w, "preprocessed input exceeds slot budget", http.StatusRequestEntityTooLarge)
			return
		}
		result := run(r.Context(), req.Job)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
}

// Limit unauthenticated connections before the TLS handshake as well.
type limitedListener struct {
	net.Listener
	permits chan struct{}
}
type limitedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
func (l limitedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.permits <- struct{}{}:
			return &limitedConn{Conn: c, release: func() { <-l.permits }}, nil
		default:
			c.Close()
		}
	}
}

func publicOffer(offer job.Capabilities) job.Capabilities {
	// Local project and link operations are never available on the wire.
	var ops []string
	filters := false
	largeFilters := false
	for _, kind := range offer.Operations {
		switch kind {
		case job.C, job.CPP, job.Entry, job.Lib, job.PreC, job.PreCPP, job.CargoLib:
			ops = append(ops, kind)
		default:
			if _, _, ok := job.NULFilter(kind); ok && offer.Check(offer.Image, kind) == nil {
				ops = append(ops, kind)
				filters = true
				largeFilters = largeFilters || job.BinaryFilter(kind)
			}
		}
	}
	offer.Operations = ops
	if !filters {
		offer.WindowsNUL = ""
	}
	if !largeFilters {
		offer.MaxFilter = 0
	}
	return offer
}

func Serve(ctx context.Context, addr string, id Identity, offer job.Capabilities, policy pool.Policy, run Runner) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	offer = publicOffer(offer)
	if err := offer.CheckFor(policy.Mode, offer.Image, ""); err != nil {
		return err
	}
	cfg, err := id.config(true)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer l.Close()
	s := &http.Server{Handler: handler(offer, policy, run), TLSConfig: cfg, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 335 * time.Second, IdleTimeout: 15 * time.Second,
		MaxHeaderBytes: 8192, TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
		BaseContext: func(net.Listener) context.Context { return ctx }}
	closed := make(chan struct{})
	go func() {
		<-ctx.Done()
		grace, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		_ = s.Shutdown(grace)
		close(closed)
	}()
	err = s.ServeTLS(limitedListener{l, make(chan struct{}, policy.Slots+8)}, "", "")
	if errors.Is(err, http.ErrServerClosed) {
		<-closed
		return nil
	}
	return err
}

func negotiate(ctx context.Context, client *http.Client, addr, image, kind string) (string, error) {
	return negotiateFor(ctx, client, addr, image, kind, "strict")
}

func negotiateFor(ctx context.Context, client *http.Client, addr, image, kind, mode string) (string, error) {
	return negotiateSize(ctx, client, addr, image, kind, mode, 0)
}

var errStreamLimit = errors.New("worker does not accept a preprocessed stream of this size")

func negotiateSize(ctx context.Context, client *http.Client, addr, image, kind, mode string, streamSize int) (string, error) {
	offer, err := fetchOffer(ctx, client, addr, image, kind, mode)
	if err != nil {
		return "", err
	}
	if streamSize > offer.MaxPreprocessed {
		return "", errStreamLimit
	}
	return offer.Digest(), nil
}

func fetchOffer(ctx context.Context, client *http.Client, addr, image, kind, mode string) (job.Capabilities, error) {
	var offer job.Capabilities
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(addr, "/")+discovery, nil)
	if err != nil {
		return offer, err
	}
	res, err := client.Do(req)
	if err != nil {
		return offer, err
	}
	defer res.Body.Close()
	raw, err := job.Read(res.Body, 8192)
	if res.StatusCode != 200 || err != nil || job.Decode(raw, &offer) != nil {
		return offer, errors.New("worker has no valid capability offer, check Chicken versions")
	}
	return offer, offer.CheckFor(mode, image, kind)
}

func Client(addr string, id Identity, image string) (Runner, error) {
	return ClientFor(addr, id, image, pool.Default)
}

func ClientFor(addr string, id Identity, image string, policy pool.Policy) (Runner, error) {
	return clientFor(addr, id, image, policy, "")
}

// FilterClient binds one owner-selected HTTPS origin to one registered pin.
// Neither the project nor the remote offer can add destinations or tools.
func FilterClient(addr string, id Identity, image string, policy pool.Policy, kind string) (Runner, error) {
	if _, _, ok := job.NULFilter(kind); !ok || policy.Mode != "strict" {
		return nil, errors.New("invalid Strict NUL filter route")
	}
	run, err := clientFor(addr, id, image, policy, kind)
	if err != nil {
		return nil, err
	}
	// Parallel build scripts share one lane per approved route.
	slot := make(chan struct{}, 1)
	return func(ctx context.Context, j job.Job) job.Result {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
			return run(ctx, j)
		case <-ctx.Done():
			return job.Result{Error: ctx.Err().Error()}
		}
	}, nil
}

func clientFor(addr string, id Identity, image string, policy pool.Policy, filter string) (Runner, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("worker must be an https://host:port origin")
	}
	cfg, err := id.config(false)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Timeout:       340 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{TLSClientConfig: cfg, TLSHandshakeTimeout: 5 * time.Second, DisableCompression: true, IdleConnTimeout: 15 * time.Second},
	}
	return dispatch(client, addr, image, policy, filter), nil
}

func dispatch(client *http.Client, addr, image string, policy pool.Policy, filter string) Runner {
	return func(ctx context.Context, j job.Job) job.Result {
		_, _, isFilter := job.NULFilter(j.Kind)
		if (isFilter || filter != "") && j.Kind != filter {
			return job.Result{Error: "operation outside approved worker route"}
		}
		if err := j.Validate(false); err != nil {
			return job.Result{Error: err.Error()}
		}
		var digest string
		if job.BinaryFilter(j.Kind) {
			offer, err := fetchOffer(ctx, client, addr, image, j.Kind, policy.Mode)
			if err != nil {
				return job.Result{Error: err.Error()}
			}
			j, err = j.LimitFilter(min(policy.FilterLimit(), offer.MaxFilter))
			if err != nil {
				return job.Result{Error: err.Error()}
			}
			digest = offer.Digest()
		} else {
			size := 0
			if j.Streamed() {
				size = j.Size()
			}
			var err error
			digest, err = negotiateSize(ctx, client, addr, image, j.Kind, policy.Mode, size)
			if errors.Is(err, errStreamLimit) {
				// Only compiler units may fall back to their original local invocation.
				return job.Result{}
			}
			if err != nil {
				return job.Result{Error: err.Error()}
			}
		}
		req, err := job.CompileRequest(ctx, strings.TrimSuffix(addr, "/")+endpoint, job.Request{Image: image, Job: j, Offer: digest})
		if err != nil {
			return job.Result{Error: err.Error()}
		}
		if err := policy.Validate(); err != nil {
			return job.Result{Error: err.Error()}
		}
		res, err := client.Do(req)
		if err != nil {
			return job.Result{Error: err.Error()}
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			msg := "worker rejected request"
			if res.StatusCode == http.StatusConflict {
				msg = "capabilities or compiler mismatch"
			}
			if res.StatusCode == http.StatusTooManyRequests {
				msg = "worker busy"
			}
			return job.Result{Error: fmt.Sprintf("%s (HTTP %d)", msg, res.StatusCode)}
		}
		if job.BinaryFilter(j.Kind) {
			result := job.ReadFilterResult(res, j.OutputLimit())
			if _, count := job.FilterCounts(j.Kind); count > 0 && result.Error == "" {
				if _, err := job.FilterOutputs(j.Kind, result.Data); err != nil {
					return job.Result{Credits: result.Credits, Error: "invalid filter output set"}
				}
			}
			return result
		}
		raw, err := job.Read(res.Body, 12<<20)
		var result job.Result
		if err != nil || job.Decode(raw, &result) != nil || len(result.Data) > job.MaxObject ||
			len(result.Error) > job.MaxLog+1024 || result.Credits < 0 || result.Credits > 1e9 ||
			(result.Error == "") == (len(result.Data) == 0) {
			return job.Result{Error: "invalid worker response"}
		}
		return result
	}
}
