package health

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"homeproxy/internal/model"
)

func TestProbeHTTPProxyAndCredentialRedaction(t *testing.T) {
	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"203.0.113.42"}`))
	}))
	defer echoSrv.Close()

	// Start a mock HTTP proxy requiring Basic auth.
	const wantUser = "iproyal_user"
	const wantPass = "super_secret_pw_999"
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Proxy-Authorization")
		expected := "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
		if auth != expected {
			http.Error(w, "Proxy Authentication Required", http.StatusProxyAuthRequired)
			return
		}
		resp, err := http.Get(r.RequestURI)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(proxySrv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	prober := NewProber(echoSrv.URL)

	// 1. Valid credentials succeed and report exit IP.
	res := prober.Check(context.Background(), model.UpstreamProxy{
		Protocol: model.ProtocolHTTP,
		Host:     host,
		Port:     port,
		Username: wantUser,
		Password: wantPass,
	})
	if !res.Healthy || res.ExitIP != "203.0.113.42" {
		t.Fatalf("expected healthy probe with exit IP 203.0.113.42, got %+v", res)
	}

	// 2. Unreachable port fails without leaking password in Error.
	badRes := prober.Check(context.Background(), model.UpstreamProxy{
		Protocol: model.ProtocolHTTP,
		Host:     "127.0.0.1",
		Port:     1,
		Username: wantUser,
		Password: wantPass,
	})
	if badRes.Healthy {
		t.Fatalf("expected unhealthy result, got %+v", badRes)
	}
	if strings.Contains(badRes.Error, wantPass) {
		t.Fatalf("error leaked proxy password: %s", badRes.Error)
	}
}

func TestProbeSOCKS5Proxy(t *testing.T) {
	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.77"))
	}))
	defer echoSrv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	const wantUser = "s5user"
	const wantPass = "s5secret_pass"

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleMockSOCKS5(c, wantUser, wantPass)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	prober := NewProber(echoSrv.URL)
	res := prober.Check(context.Background(), model.UpstreamProxy{
		Protocol: model.ProtocolSOCKS5,
		Host:     host,
		Port:     port,
		Username: wantUser,
		Password: wantPass,
	})
	if !res.Healthy || res.ExitIP != "198.51.100.77" {
		t.Fatalf("expected healthy SOCKS5 probe, got %+v", res)
	}

	// Wrong password must fail and never leak password.
	badRes := prober.Check(context.Background(), model.UpstreamProxy{
		Protocol: model.ProtocolSOCKS5,
		Host:     host,
		Port:     port,
		Username: wantUser,
		Password: "wrong_password_123",
	})
	if badRes.Healthy || strings.Contains(badRes.Error, "wrong_password_123") {
		t.Fatalf("unexpected SOCKS5 bad auth result: %+v", badRes)
	}
}

func handleMockSOCKS5(c net.Conn, wantUser, wantPass string) {
	defer c.Close()
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	_, _ = c.Write([]byte{0x05, 0x02}) // Require user/pass auth

	var authHdr [2]byte
	if _, err := io.ReadFull(c, authHdr[:]); err != nil {
		return
	}
	uBuf := make([]byte, authHdr[1])
	if _, err := io.ReadFull(c, uBuf); err != nil {
		return
	}
	var pLen [1]byte
	if _, err := io.ReadFull(c, pLen[:]); err != nil {
		return
	}
	pBuf := make([]byte, pLen[0])
	if _, err := io.ReadFull(c, pBuf); err != nil {
		return
	}
	if string(uBuf) != wantUser || string(pBuf) != wantPass {
		_, _ = c.Write([]byte{0x01, 0x01})
		return
	}
	_, _ = c.Write([]byte{0x01, 0x00})

	var reqHdr [4]byte
	if _, err := io.ReadFull(c, reqHdr[:]); err != nil {
		return
	}
	var targetHost string
	switch reqHdr[3] {
	case 0x01:
		var ip [4]byte
		_, _ = io.ReadFull(c, ip[:])
		targetHost = net.IP(ip[:]).String()
	case 0x03:
		var ln [1]byte
		_, _ = io.ReadFull(c, ln[:])
		h := make([]byte, ln[0])
		_, _ = io.ReadFull(c, h)
		targetHost = string(h)
	default:
		return
	}
	var portBuf [2]byte
	_, _ = io.ReadFull(c, portBuf[:])
	targetPort := int(portBuf[0])<<8 | int(portBuf[1])

	dst, err := net.Dial("tcp", net.JoinHostPort(targetHost, strconv.Itoa(targetPort)))
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer dst.Close()
	_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})

	go func() { _, _ = io.Copy(dst, c) }()
	_, _ = io.Copy(c, dst)
}
