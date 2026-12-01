package scripts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

const linkedInAuthGuard = `() => location.origin !== 'https://www.linkedin.com' || /^\/(login|uas|checkpoint|authwall)(\/|$)/.test(location.pathname) || Boolean(document.querySelector('form[action*="login-submit"]'))`

// Provider supplies browser extractor scripts, content digests, and the
// LinkedIn authentication-wall predicate.
type Provider interface {
	Build(id string, args ...any) (string, error)
	Digest(id string) (string, bool)
	CombinedDigest() string
	AllIDs() []string
	AuthGuard() string
}

// Registry loads, digests, composes, and optionally overlays LinkedIn browser
// extractor scripts from an embedded FS and an optional override fs.FS.
type Registry struct {
	mu             sync.RWMutex
	sources        map[string]string
	digests        map[string]string
	ids            []string
	combinedDigest string
}

var _ Provider = (*Registry)(nil)

// NewRegistry constructs a Registry backed by the embedded scripts, optionally
// overlaying or adding *.js files from override.
func NewRegistry(override fs.FS) (*Registry, error) {
	reg := &Registry{}
	if err := reg.Reload(override); err != nil {
		return nil, err
	}
	return reg, nil
}

// Reload replaces the active script set with the embedded scripts plus any
// *.js files found in override. On error, existing state is left untouched.
func (r *Registry) Reload(override fs.FS) error {
	sources, digests, ids, combined, err := loadRegistryState(override)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.sources = sources
	r.digests = digests
	r.ids = ids
	r.combinedDigest = combined
	r.mu.Unlock()
	return nil
}

// AuthGuard returns the JavaScript predicate function that detects LinkedIn
// auth walls, checkpoints, and off-origin redirects.
func (r *Registry) AuthGuard() string {
	return linkedInAuthGuard
}

// Digest returns the "sha256:<hex>" digest for id and whether id exists.
func (r *Registry) Digest(id string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.digests[id]
	return d, ok
}

// CombinedDigest returns a deterministic "sha256:<hex>" digest covering all
// loaded scripts in sorted ID order.
func (r *Registry) CombinedDigest() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.combinedDigest
}

// AllIDs returns a sorted copy of all script IDs registered in the Registry.
func (r *Registry) AllIDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.ids))
	copy(out, r.ids)
	return out
}

// Build constructs a self-executing JavaScript expression for id with optional
// JSON-encoded arguments, composing companion scripts when required.
func (r *Registry) Build(id string, args ...any) (string, error) {
	r.mu.RLock()
	src, ok := r.sources[id]
	if !ok {
		r.mu.RUnlock()
		return "", fmt.Errorf("unknown script %q", id)
	}

	switch id {
	case "jobs":
		jobCards, hasCards := r.sources["job_cards"]
		r.mu.RUnlock()
		if !hasCards {
			return "", fmt.Errorf("script %q missing companion %q", id, "job_cards")
		}
		return buildComposedJobs(src, jobCards, args)

	case "job":
		jobCards, hasCards := r.sources["job_cards"]
		jobDesc, hasDesc := r.sources["job_description"]
		r.mu.RUnlock()
		if !hasCards {
			return "", fmt.Errorf("script %q missing companion %q", id, "job_cards")
		}
		if !hasDesc {
			return "", fmt.Errorf("script %q missing companion %q", id, "job_description")
		}
		if len(args) != 0 {
			return "", fmt.Errorf("script %q expects 0 arguments, got %d", id, len(args))
		}
		return "((" + src + ")((" + jobCards + "), (" + jobDesc + ")))", nil

	case "job_companies":
		records, hasRecords := r.sources["job_company_records"]
		r.mu.RUnlock()
		if !hasRecords {
			return "", fmt.Errorf("script %q missing companion %q", id, "job_company_records")
		}
		return buildComposedJobCompanies(src, records, args)

	default:
		r.mu.RUnlock()
		return buildStandalone(src, args)
	}
}

func buildComposedJobs(src, jobCards string, args []any) (string, error) {
	callArgs := make([]string, 0, 1+len(args))
	callArgs = append(callArgs, "("+jobCards+")")
	for _, arg := range args {
		encoded, err := encodeJSArg(arg)
		if err != nil {
			return "", err
		}
		callArgs = append(callArgs, encoded)
	}
	return "((" + src + ")(" + strings.Join(callArgs, ", ") + "))", nil
}

func buildComposedJobCompanies(src, records string, args []any) (string, error) {
	if len(args) > 1 {
		return "", fmt.Errorf("script %q expects at most 1 argument, got %d", "job_companies", len(args))
	}
	var query any = ""
	if len(args) == 1 {
		query = args[0]
	}
	encodedQuery, err := encodeJSArg(query)
	if err != nil {
		return "", err
	}
	return "((" + src + ")(" + encodedQuery + ", (" + records + ")))", nil
}

func buildStandalone(src string, args []any) (string, error) {
	if len(args) == 0 {
		if isIIFE(src) {
			return src, nil
		}
		return "(() => (" + src + ")())()", nil
	}
	encodedArgs := make([]string, 0, len(args))
	for _, arg := range args {
		encoded, err := encodeJSArg(arg)
		if err != nil {
			return "", err
		}
		encodedArgs = append(encodedArgs, encoded)
	}
	return "((" + src + ")(" + strings.Join(encodedArgs, ", ") + "))", nil
}

func loadRegistryState(override fs.FS) (map[string]string, map[string]string, []string, string, error) {
	sources := make(map[string]string)
	if err := readScriptsFromFS(Embedded, sources, false); err != nil {
		return nil, nil, nil, "", err
	}
	if override != nil {
		if err := readScriptsFromFS(override, sources, true); err != nil {
			return nil, nil, nil, "", err
		}
	}

	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	digests := make(map[string]string, len(ids))
	combined := sha256.New()
	for _, id := range ids {
		sum := sha256.Sum256([]byte(sources[id]))
		digest := "sha256:" + hex.EncodeToString(sum[:])
		digests[id] = digest
		combined.Write([]byte(id))
		combined.Write([]byte{0})
		combined.Write([]byte(digest))
		combined.Write([]byte{'\n'})
	}
	combinedDigest := "sha256:" + hex.EncodeToString(combined.Sum(nil))
	return sources, digests, ids, combinedDigest, nil
}

func readScriptsFromFS(fsys fs.FS, dst map[string]string, isOverride bool) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		if isOverride && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read scripts directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".js") {
			continue
		}
		data, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return fmt.Errorf("read script %s: %w", entry.Name(), err)
		}
		if len(bytes.TrimSpace(data)) == 0 {
			return fmt.Errorf("script %s is empty", entry.Name())
		}
		id := strings.TrimSuffix(entry.Name(), ".js")
		dst[id] = string(data)
	}
	return nil
}

func encodeJSArg(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode script argument: %w", err)
	}
	return string(b), nil
}

// isIIFE detects whether src (ignoring leading comments and trailing semicolon)
// is already an immediately-invoked function expression such as (() => { ... })().
func isIIFE(src string) bool {
	s := stripLeadingJSComments(src)
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, ";")
	s = strings.TrimSpace(s)
	hasFuncPrefix := strings.HasPrefix(s, "(()") ||
		strings.HasPrefix(s, "(async (") ||
		strings.HasPrefix(s, "(async(") ||
		strings.HasPrefix(s, "(function")
	if !hasFuncPrefix {
		return false
	}
	return strings.HasSuffix(s, ")()") || strings.HasSuffix(s, "())")
}

func stripLeadingJSComments(src string) string {
	s := src
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "//"):
			if nl := strings.IndexByte(s, '\n'); nl >= 0 {
				s = s[nl+1:]
			} else {
				return ""
			}
		case strings.HasPrefix(s, "/*"):
			if end := strings.Index(s[2:], "*/"); end >= 0 {
				s = s[2+end+2:]
			} else {
				return s
			}
		default:
			return s
		}
	}
}
