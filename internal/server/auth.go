package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// HeaderTimestamp carries the Unix epoch timestamp in seconds for HMAC request signing.
	HeaderTimestamp = "X-Workey-Timestamp"
	// HeaderSignature carries the HMAC-SHA256 signature formatted as "sha256=<hex>".
	HeaderSignature = "X-Workey-Signature"
	// DefaultReplayWindow is the maximum allowed clock skew for signed requests.
	DefaultReplayWindow = 60 * time.Second

	maxAuthBodyBytes = 1 << 20 // 1 MiB
	signaturePrefix  = "sha256="
)

// SignPayload computes the HMAC-SHA256 signature over the canonical request string
// "<method>\n<path>\n<timestamp>\n<sha256_hex(body)>" and returns "sha256=<hex>".
func SignPayload(secret, method, path, timestamp string, body []byte) string {
	bodySum := sha256.Sum256(body)
	canonical := method + "\n" + path + "\n" + timestamp + "\n" + hex.EncodeToString(bodySum[:])
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(canonical))
	return signaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

// SignRequest populates X-Workey-Timestamp and X-Workey-Signature on req using body and now.
func SignRequest(req *http.Request, secret string, body []byte, now time.Time) {
	if req == nil || req.URL == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	sig := SignPayload(secret, req.Method, req.URL.Path, ts, body)
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderSignature, sig)
}

func withHMACAuth(secret string, publicHealth bool, now func() time.Time, next http.Handler) http.Handler {
	if now == nil {
		now = time.Now
	}
	maxSkewSeconds := int64(DefaultReplayWindow / time.Second)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if publicHealth && r.Method == http.MethodGet && r.URL.Path == "/v1/health" {
			next.ServeHTTP(w, r)
			return
		}

		tsStr := strings.TrimSpace(r.Header.Get(HeaderTimestamp))
		sig := strings.TrimSpace(r.Header.Get(HeaderSignature))
		if tsStr == "" || sig == "" {
			writeUnauthorized(w)
			return
		}

		ts, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil {
			writeUnauthorized(w)
			return
		}

		delta := now().Unix() - ts
		if delta < 0 {
			delta = -delta
		}
		if delta > maxSkewSeconds {
			writeUnauthorized(w)
			return
		}

		var body []byte
		if r.Body != nil {
			limited := io.LimitReader(r.Body, maxAuthBodyBytes+1)
			body, err = io.ReadAll(limited)
			_ = r.Body.Close()
			if err != nil {
				writeUnauthorized(w)
				return
			}
			if len(body) > maxAuthBodyBytes {
				writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds 1 MiB limit", false)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		expected := SignPayload(secret, r.Method, r.URL.Path, tsStr, body)
		if !hmac.Equal([]byte(sig), []byte(expected)) {
			writeUnauthorized(w)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func writeUnauthorized(w http.ResponseWriter) {
	writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing HMAC signature", false)
}
