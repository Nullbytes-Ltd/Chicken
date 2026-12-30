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
	if r.Header.Get("Content-Type") == job.StreamType {
		if r.ContentLength <= 0 || len(r.TransferEncoding) != 0 {
			return req, http.StatusLengthRequired
		}
		var err error
		req, err = job.ReadFrame(r.Body, r.ContentLength)
		if err != nil || local && (req.Image != "" || req.Offer != "") {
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

func Serve(ctx context.Context, addr string, id Identity, offer job.Capabilities, policy pool.Policy, run Runner) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	// Local project and link operations are never available on the wire.
	var ops []string
	for _, kind := range offer.Operations {
		switch kind {
		case job.C, job.CPP, job.Entry, job.Lib, job.PreC, job.PreCPP, job.CargoLib:
			ops = append(ops, kind)
		}
	}
	offer.Operations = ops
	// Keep initiator-only details out of the protocol and its offer digest.
	offer.WindowsNUL = ""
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
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(addr, "/")+discovery, nil)
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, err := job.Read(res.Body, 8192)
	var offer job.Capabilities
	if res.StatusCode != 200 || err != nil || job.Decode(raw, &offer) != nil {
		return "", errors.New("worker has no valid capability offer, check Chicken versions")
	}
	if err := offer.CheckFor(mode, image, kind); err != nil {
		return "", err
	}
	if streamSize > offer.MaxPreprocessed {
		return "", errStreamLimit
	}
	return offer.Digest(), nil
}

func Client(addr string, id Identity, image string) (Runner, error) {
	return ClientFor(addr, id, image, pool.Default)
}

func ClientFor(addr string, id Identity, image string, policy pool.Policy) (Runner, error) {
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
	return func(ctx context.Context, j job.Job) job.Result {
		if err := j.Validate(false); err != nil {
			return job.Result{Error: err.Error()}
		}
		size := 0
		if j.Streamed() {
			size = j.Size()
		}
		digest, err := negotiateSize(ctx, client, addr, image, j.Kind, policy.Mode, size)
		if errors.Is(err, errStreamLimit) {
			// Preflight only. No bytes have gone to the peer. The project
			// relay will request the original local compiler invocation.
			return job.Result{}
		}
		if err != nil {
			return job.Result{Error: err.Error()}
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
		raw, err := job.Read(res.Body, 12<<20)
		var result job.Result
		if err != nil || job.Decode(raw, &result) != nil || len(result.Data) > job.MaxObject ||
			len(result.Error) > job.MaxLog+1024 || result.Credits < 0 || result.Credits > 1e9 ||
			(result.Error == "") == (len(result.Data) == 0) {
			return job.Result{Error: "invalid worker response"}
		}
		return result
	}, nil
}
