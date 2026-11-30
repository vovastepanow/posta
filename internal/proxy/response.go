package proxy

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// Bounds apply only to the scraping pool, not to media downloads or posting.
// The encoded limit counts HTTP body bytes; tunnel accounting is separate.
const (
	ScraperDecodedLimit = 64 << 20
	ScraperEncodedLimit = ScraperDecodedLimit + (1 << 20)
)

// ResponseLimits preserves the caller's existing decoded limit, allowing one
// extra byte to detect truncation, plus room for encoding and tunnel overhead.
type ResponseLimits struct {
	Encoded, Decoded, Tunnel int64
}

type responseLimitKey struct{}

func WithScraperResponseLimit(ctx context.Context, maxBytes int64) context.Context {
	if maxBytes <= 0 {
		return ctx
	}
	return context.WithValue(ctx, responseLimitKey{}, maxBytes)
}

func ScraperResponseLimits(ctx context.Context) ResponseLimits {
	decoded := int64(ScraperDecodedLimit)
	if n, ok := ctx.Value(responseLimitKey{}).(int64); ok && n > 0 && n < decoded {
		decoded = n + 1
	}
	return ResponseLimits{
		Decoded: decoded,
		Encoded: decoded + (1 << 20),
		Tunnel: decoded + (8 << 20),
	}
}

var ErrResponseTooLarge = errors.New("scraper response exceeds size limit")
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

// strictReader reports overflow instead of silently returning a truncated
// document. At an exact boundary a single-byte probe distinguishes EOF.
type strictReader struct {
	r io.Reader
	n int64
}

func (r *strictReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.n == 0 {
		var extra [1]byte
		n, err := r.r.Read(extra[:])
		if n > 0 {
			return 0, ErrResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > r.n {
		p = p[:int(r.n)]
	}
	n, err := r.r.Read(p)
	r.n -= int64(n)
	return n, err
}

type boundedBody struct {
	io.Reader
	close func() error
}

func (b *boundedBody) Close() error { return b.close() }

// BoundScraperResponse takes ownership of the body, even on failure. Decode
// in a stream; never allocate a buffer sized from the remote Content-Length.
// Zstd's window/memory and concurrency are separately capped.
func BoundScraperResponse(resp *http.Response, profile ...ResponseLimits) error {
	if resp.Body == nil || resp.Body == http.NoBody {
		return nil
	}
	if resp.Request != nil && resp.Request.Method == http.MethodHead || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		return nil
	}
	original := resp.Body
	limits := ScraperResponseLimits(context.Background())
	if len(profile) > 0 {
		limits = profile[0]
	}
	encodedLimit, decodedLimit := limits.Encoded, limits.Decoded
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		encodedLimit = 64 << 10
		decodedLimit = 64 << 10
	}
	if resp.ContentLength > encodedLimit {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			_ = original.Close()
			return ErrResponseTooLarge
		}
		// Preserve status, Retry-After and Location without downloading a
		// large error or redirect body.
		_ = original.Close()
		resp.Body = http.NoBody
		resp.ContentLength = 0
		resp.Header.Del("Content-Length")
		return nil
	}
	var reader io.Reader = &strictReader{r: original, n: encodedLimit}
	closeDecoder := func() {}
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch encoding {
	case "", "identity":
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
		decoder, err := zstd.NewReader(reader, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(32<<20))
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
	if encoding != "" && encoding != "identity" {
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
	}
	resp.Body = &boundedBody{
		Reader: &strictReader{r: reader, n: decodedLimit},
		close: func() error {
			closeDecoder()
			return original.Close()
		},
	}
	return nil
}
