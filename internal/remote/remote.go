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
		b, err := job.Read(r.Body, job.MaxWire)
		if err != nil {
			http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
			return
		}
		var req job.Request
		// File bytes are base64 and valid names contain no commas. Limit
		// separators before decoding to bound even arrays of null entries.
		if bytes.Count(b, []byte(",")) > 3*job.MaxFiles+16 || job.Decode(b, &req) != nil || req.Job.Validate(false) != nil {
			http.Error(w, "invalid compile request", http.StatusBadRequest)
			return
		}
		if req.Offer != offer.Digest() || offer.CheckFor(policy.Mode, req.Image, req.Job.Kind) != nil {
			http.Error(w, "toolchain mismatch", http.StatusConflict)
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
		digest, err := negotiateFor(ctx, client, addr, image, j.Kind, policy.Mode)
		if err != nil {
			return job.Result{Error: err.Error()}
		}
		data, err := json.Marshal(job.Request{Image: image, Job: j, Offer: digest})
		if err != nil || len(data) > job.MaxWire {
			return job.Result{Error: "request too large"}
		}
		req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(addr, "/")+endpoint, bytes.NewReader(data))
		if err != nil {
			return job.Result{Error: err.Error()}
		}
		req.Header.Set("Content-Type", "application/json")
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
