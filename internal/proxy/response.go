package proxy

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// Existing callers use this error to report their own response size policies.
var ErrResponseTooLarge = errors.New("HTTP response exceeds caller size limit")
var ErrUnsupportedEncoding = errors.New("unsupported scraper content encoding")

// ScraperRequest leaves the original request unchanged across redirects and
// retries. Explicit negotiation disables net/http's automatic gzip decoding.
func ScraperRequest(req *http.Request) *http.Request {
	if req.Method != http.MethodGet || req.Header.Get("Range") != "" || req.Header.Get("Accept-Encoding") != "" {
		return req
	}
	out := req.Clone(req.Context())
	out.Header.Set("Accept-Encoding", "gzip, br, zstd")
	return out
}

type decodedBody struct {
	io.Reader
	close func() error
}

func (b *decodedBody) Close() error { return b.close() }

// DecodeScraperResponse streams the complete response without introducing
// transport-level payload limits. Individual parsers keep their own policies.
func DecodeScraperResponse(resp *http.Response) error {
	if resp.Body == nil || resp.Body == http.NoBody {
		return nil
	}
	if resp.Request != nil && resp.Request.Method == http.MethodHead || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		return nil
	}
	original := resp.Body
	var reader io.Reader = original
	closeDecoder := func() {}
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch encoding {
	case "", "identity":
		return nil
	case "gzip", "x-gzip":
		decoder, err := gzip.NewReader(reader)
		if err != nil {
			_ = original.Close()
			return err
		}
		reader = decoder
		closeDecoder = func() { _ = decoder.Close() }
	case "br":
		reader = brotli.NewReader(reader)
	case "zstd":
		decoder, err := zstd.NewReader(reader, zstd.WithDecoderConcurrency(1))
		if err != nil {
			_ = original.Close()
			return err
		}
		reader = decoder
		closeDecoder = decoder.Close
	default:
		_ = original.Close()
		return ErrUnsupportedEncoding
	}
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Uncompressed = true
	resp.Body = &decodedBody{
		Reader: reader,
		close: func() error {
			closeDecoder()
			return original.Close()
		},
	}
	return nil
}
