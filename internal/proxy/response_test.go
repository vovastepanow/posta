package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

func encodeResponse(t *testing.T, encoding string, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	var w io.WriteCloser
	switch encoding {
	case "gzip":
		w = gzip.NewWriter(&b)
	case "br":
		w = brotli.NewWriter(&b)
	case "zstd":
		encoder, err := zstd.NewWriter(&b, zstd.WithEncoderConcurrency(1))
		if err != nil {
			t.Fatal(err)
		}
		w = encoder
	default:
		return data
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func responseFor(encoding string, data []byte) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Encoding": []string{encoding},
		},
		ContentLength: int64(len(data)),
		Body:          io.NopCloser(bytes.NewReader(data)),
	}
}

func TestScraperCompression(t *testing.T) {
	plain := []byte(strings.Repeat("Posta test content\n", 1024))
	for _, encoding := range []string{"identity", "gzip", "br", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			resp := responseFor(encoding, encodeResponse(t, encoding, plain))
			if err := BoundScraperResponse(resp); err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, err := io.ReadAll(resp.Body)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("wrong decoded response: %v", err)
			}
			if encoding != "identity" && (resp.ContentLength != -1 || resp.Header.Get("Content-Encoding") != "" || !resp.Uncompressed) {
				t.Fatal("incorrect decoded headers")
			}
		})
	}
}

func TestScraperCompressionLimits(t *testing.T) {
	profile := ResponseLimits{Encoded: 4 << 20, Decoded: 16 << 20, Tunnel: 24 << 20}
	resp := responseFor("identity", bytes.Repeat([]byte("x"), int(profile.Encoded)+1))
	if !errors.Is(BoundScraperResponse(resp, profile), ErrResponseTooLarge) {
		t.Fatal("oversized Content-Length not rejected")
	}
	resp = responseFor("identity", bytes.Repeat([]byte("x"), int(profile.Encoded)+1))
	resp.ContentLength = -1
	if err := BoundScraperResponse(resp, profile); err != nil {
		t.Fatal(err)
	}
	_, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("oversized chunked response: %v", err)
	}
	resp = responseFor("gzip", encodeResponse(t, "gzip", bytes.Repeat([]byte("x"), int(profile.Decoded)+1)))
	if err := BoundScraperResponse(resp, profile); err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("decompression overflow: %v", err)
	}
	resp = responseFor("identity", bytes.Repeat([]byte("x"), int(profile.Encoded)))
	if err := BoundScraperResponse(resp, profile); err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("exact limit rejected: %v", err)
	}
}

func TestScraperRequestAndErrorBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://example.com", nil)
	out := ScraperRequest(req)
	if req.Header.Get("Accept-Encoding") != "" || out.Header.Get("Accept-Encoding") != "gzip, br, zstd" {
		t.Fatal("request mutated or negotiation missing")
	}
	req.Header.Set("Range", "bytes=0-99")
	if ScraperRequest(req) != req {
		t.Fatal("range request rewritten")
	}
	resp := responseFor("identity", bytes.Repeat([]byte("x"), 1<<20))
	resp.StatusCode = http.StatusTooManyRequests
	resp.Header.Set("Retry-After", "90")
	if err := BoundScraperResponse(resp); err != nil || resp.Body != http.NoBody || resp.Header.Get("Retry-After") != "90" {
		t.Fatal("large rate-limit body was not discarded safely")
	}
	resp = responseFor("unknown", []byte("bad"))
	if !errors.Is(BoundScraperResponse(resp), ErrUnsupportedEncoding) {
		t.Fatal("unknown encoding accepted")
	}
}

func TestScraperResponseLimitsPreserveCallerBudget(t *testing.T) {
	for _, size := range []int64{2 << 20, 4 << 20, 8 << 20, 32 << 20} {
		ctx := WithScraperResponseLimit(context.Background(), size)
		p := ScraperResponseLimits(ctx)
		if p.Decoded != size+1 || p.Encoded < p.Decoded || p.Tunnel <= p.Encoded {
			t.Fatalf("caller limit %d not preserved: %+v", size, p)
		}
	}
	p := ScraperResponseLimits(context.Background())
	if p.Decoded != 64<<20 {
		t.Fatal("legacy generic GET limit reduced")
	}
	data := bytes.Repeat([]byte("x"), (4<<20)+1)
	resp := responseFor("identity", data)
	if err := BoundScraperResponse(resp, ScraperResponseLimits(WithScraperResponseLimit(context.Background(), 8<<20))); err != nil {
		t.Fatal("legitimate large response rejected:", err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("legitimate large response truncated:", err)
	}
}
