package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// challenge uses the same socket that the candidate will own after admission.
func challenge(ctx context.Context, mode, address, token string) error {
	if len(token) < 16 || len(token) > 128 {
		return errors.New("invalid challenge length")
	}
	switch mode {
	case "listen":
		host, p, err := net.SplitHostPort(address)
		if err != nil || net.ParseIP(host) == nil || net.ParseIP(host).IsUnspecified() {
			return errors.New("expected a concrete IP and port")
		}
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return errors.New("invalid listener port")
		}
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		server := http.Server{ReadHeaderTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, token)
		})}
		stop := context.AfterFunc(ctx, func() { _ = server.Close() })
		defer stop()
		return server.Serve(listener)
	case "probe":
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "http" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("invalid probe target")
		}
		req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
		if err != nil {
			return err
		}
		client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(token)+1)))
		if err != nil || resp.StatusCode != http.StatusOK || string(body) != token {
			return errors.New("challenge did not match")
		}
		return nil
	default:
		return errors.New("unknown helper mode")
	}
}
