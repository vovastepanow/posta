package proxy

import (
	"bytes"
	"compress/gzip"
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
			if err := DecodeScraperResponse(resp); err != nil {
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

func TestScraperCompressionDoesNotTruncateLargeResponses(t *testing.T) {
	for _, encoding := range []string{"identity", "gzip", "br", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			plain := bytes.Repeat([]byte("x"), (17<<20)+1)
			resp := responseFor(encoding, encodeResponse(t, encoding, plain))
			if err := DecodeScraperResponse(resp); err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, err := io.ReadAll(resp.Body)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("large response was truncated: %v", err)
			}
		})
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
	if err := DecodeScraperResponse(resp); err != nil || resp.Header.Get("Retry-After") != "90" {
		t.Fatal("rate-limit response was not preserved")
	}
	defer resp.Body.Close()
	if n, err := io.Copy(io.Discard, resp.Body); err != nil || n != 1<<20 {
		t.Fatalf("error response was truncated: %d %v", n, err)
	}
	resp = responseFor("unknown", []byte("bad"))
	if !errors.Is(DecodeScraperResponse(resp), ErrUnsupportedEncoding) {
		t.Fatal("unknown encoding accepted")
	}
}
