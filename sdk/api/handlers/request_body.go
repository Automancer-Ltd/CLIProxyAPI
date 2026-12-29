package handlers

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	log "github.com/sirupsen/logrus"
)

// MaxRequestBodyBytesContextKey stores the configured request body size limit (in bytes) on the Gin context.
const MaxRequestBodyBytesContextKey = "maxRequestBodyBytes"

// maxRequestBodyPreallocBytes caps initial buffer preallocation from Content-Length
// to prevent unbounded memory allocation from spoofed headers while covering typical
// multi-megabyte base64 payloads in a single allocation.
const maxRequestBodyPreallocBytes = 4 << 20

// ReadRawRequestBody reads the raw HTTP request body without Content-Encoding decoding,
// preallocating from Content-Length when available to avoid io.ReadAll slice-doubling copies.
func ReadRawRequestBody(c *gin.Context) ([]byte, error) {
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return nil, errors.New("cannot read nil body")
	}
	maxBytes := c.GetInt64(MaxRequestBodyBytesContextKey)
	return readAllWithContentLengthHint(c.Request.Body, c.Request.ContentLength, maxBytes)
}

func readAllWithContentLengthHint(r io.Reader, contentLength, maxBytes int64) ([]byte, error) {
	if contentLength <= 0 || contentLength > maxRequestBodyPreallocBytes || (maxBytes > 0 && contentLength > maxBytes) {
		return io.ReadAll(r)
	}
	// Allocate one extra byte so an exact Content-Length body hits EOF without triggering slice growth.
	buf := make([]byte, 0, int(contentLength)+1)
	for {
		if len(buf) == cap(buf) {
			buf = append(buf, 0)[:len(buf)]
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return buf, err
		}
	}
}

// MaxJSONNesting is the deepest object and array nesting accepted in a request. The schema
// translators keep a path per level, so their time and memory grow with the square of the depth:
// a 390 KB tool schema nested 40,000 deep exhausted a hub capped at 4 GB.
const MaxJSONNesting = 512

// ErrJSONNestingTooDeep refuses a request nested past MaxJSONNesting.
var ErrJSONNestingTooDeep = fmt.Errorf("request JSON is invalid or nested more than %d levels deep", MaxJSONNesting)

// JSONNestingTooDeep reports a JSON object or array nested past MaxJSONNesting. A body with enough
// brackets to be too deep must also be valid JSON: the handlers parse leniently, so a byte before the
// first bracket or a stray quote would otherwise hide nesting from this count that they still read.
func JSONNestingTooDeep(body []byte) bool {
	if bytes.Count(body, []byte{'{'})+bytes.Count(body, []byte{'['}) <= MaxJSONNesting {
		return false
	}
	if !json.Valid(body) {
		return true
	}
	depth := 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '{', '[':
			depth++
			if depth > MaxJSONNesting {
				return true
			}
		case '}', ']':
			depth--
		case '"':
			// Skip the string: brackets inside it do not nest.
			for i++; i < len(body); i++ {
				next := bytes.IndexByte(body[i:], '"')
				if next < 0 {
					return false
				}
				i += next
				escapes := 0
				for body[i-1-escapes] == '\\' {
					escapes++
				}
				if escapes%2 == 0 {
					break
				}
			}
		}
	}
	return false
}

// ReadPlainRequestBody is ReadRawRequestBody for handlers that parse the body as it was sent.
func ReadPlainRequestBody(c *gin.Context) ([]byte, error) {
	return refuseDeepJSON(ReadRawRequestBody(c))
}

// ReadRequestBody reads the incoming request body and decodes supported
// Content-Encoding values before handlers inspect JSON fields.
func ReadRequestBody(c *gin.Context) ([]byte, error) {
	return refuseDeepJSON(readDecodedRequestBody(c))
}

func refuseDeepJSON(body []byte, err error) ([]byte, error) {
	if err == nil && JSONNestingTooDeep(body) {
		return nil, ErrJSONNestingTooDeep
	}
	return body, err
}

func readDecodedRequestBody(c *gin.Context) ([]byte, error) {
	maxBytes := int64(0)
	if c != nil {
		maxBytes = c.GetInt64(MaxRequestBodyBytesContextKey)
	}
	raw, err := ReadRawRequestBody(c)
	if err != nil {
		return nil, err
	}

	encoding := ""
	if c != nil && c.Request != nil {
		encoding = strings.TrimSpace(c.Request.Header.Get("Content-Encoding"))
	}
	if encoding == "" || strings.EqualFold(encoding, "identity") {
		return raw, nil
	}

	decoded, err := decodeRequestBody(raw, encoding, maxBytes)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return nil, err
		}
		if json.Valid(raw) {
			return raw, nil
		}
		return nil, err
	}
	// The body is now plaintext: drop Content-Encoding so nothing downstream
	// (executors, plugins, header passthrough) decodes or forwards it again.
	c.Request.Header.Del("Content-Encoding")
	return decoded, nil
}

func decodeRequestBody(raw []byte, encoding string, maxBytes int64) ([]byte, error) {
	parts := strings.Split(encoding, ",")
	body := raw
	for i := len(parts) - 1; i >= 0; i-- {
		enc := strings.ToLower(strings.TrimSpace(parts[i]))
		switch enc {
		case "", "identity":
			continue
		case "zstd":
			decoded, err := decodeZstdRequestBody(body, maxBytes)
			if err != nil {
				return nil, err
			}
			body = decoded
		case "gzip", "x-gzip":
			decoded, err := decodeGzipRequestBody(body, maxBytes)
			if err != nil {
				return nil, err
			}
			body = decoded
		default:
			return nil, fmt.Errorf("unsupported request content encoding: %s", enc)
		}
	}
	return body, nil
}

func decodeGzipRequestBody(raw []byte, maxBytes int64) ([]byte, error) {
	gzReader, errNewReader := gzip.NewReader(bytes.NewReader(raw))
	if errNewReader != nil {
		return nil, fmt.Errorf("failed to create gzip request decoder: %w", errNewReader)
	}
	defer func() {
		if errClose := gzReader.Close(); errClose != nil {
			log.Warnf("failed to close gzip request decoder: %v", errClose)
		}
	}()

	var reader io.Reader = gzReader
	if maxBytes > 0 && maxBytes < math.MaxInt64 {
		reader = io.LimitReader(gzReader, maxBytes+1)
	}
	decoded, errReadAll := io.ReadAll(reader)
	if errReadAll != nil {
		return nil, fmt.Errorf("failed to decode gzip request body: %w", errReadAll)
	}
	if maxBytes > 0 && int64(len(decoded)) > maxBytes {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}
	return decoded, nil
}

// minZstdWindowBytes is the smallest window limit used for decoding: it covers every zstd level up to 19.
const minZstdWindowBytes = 8 << 20

func decodeZstdRequestBody(raw []byte, maxBytes int64) ([]byte, error) {
	var options []zstd.DOption
	if maxBytes > 0 && maxBytes < zstd.MaxWindowSize {
		// The decoder allocates the window a frame declares before it yields a byte. A one-shot
		// frame declares its whole content as the window, so a window past maxBytes is too large.
		options = append(options, zstd.WithDecoderMaxWindow(uint64(max(maxBytes, minZstdWindowBytes))))
	}
	decoder, err := zstd.NewReader(bytes.NewReader(raw), options...)
	if err != nil {
		return nil, fmt.Errorf("failed to create zstd request decoder: %w", err)
	}
	defer decoder.Close()

	var reader io.Reader = decoder
	if maxBytes > 0 && maxBytes < math.MaxInt64 {
		reader = io.LimitReader(decoder, maxBytes+1)
	}
	decoded, err := io.ReadAll(reader)
	if len(options) > 0 && (errors.Is(err, zstd.ErrWindowSizeExceeded) || errors.Is(err, zstd.ErrDecoderSizeExceeded)) {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to decode zstd request body: %w", err)
	}
	if maxBytes > 0 && int64(len(decoded)) > maxBytes {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}
	return decoded, nil
}
