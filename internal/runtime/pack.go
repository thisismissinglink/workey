// Package runtime implements a pure-Go embedded JavaScript pack runner
// backed by a pool of pre-compiled goja runtimes.
package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/dop251/goja"
)

// Supported operation authentication modes declared in pack manifests.
const (
	AuthNone = "none"
	AuthPool = "pool"
	AuthUser = "user"
)

// ParamDef describes a single operation parameter in a pack manifest.
type ParamDef struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
}

// OperationDef declaratively defines one pack operation and its JS script.
type OperationDef struct {
	Name        string     `json:"name"`
	Auth        string     `json:"auth"` // "none" | "pool" | "user"
	Script      string     `json:"script"`
	Description string     `json:"description"`
	Params      []ParamDef `json:"params,omitempty"`
}

// Manifest describes a pack's metadata, optional shared JS library, and operations.
type Manifest struct {
	Name       string         `json:"name"`
	Version    string         `json:"version"`
	BaseURL    string         `json:"base_url"`
	CommonJS   string         `json:"common_js,omitempty"`
	Operations []OperationDef `json:"operations"`
}

type compiledScript struct {
	name    string
	digest  string
	program *goja.Program
}

// Pack holds a validated manifest, script digests, and pre-compiled JS programs.
type Pack struct {
	manifest       Manifest
	operationsByID map[string]OperationDef
	scriptDigests  map[string]string
	commonProgram  *goja.Program
	scriptPrograms []compiledScript
	combinedDigest string
}

// LoadPack loads, validates, hashes, and pre-compiles a JS pack from fsys at dir.
func LoadPack(fsys fs.FS, dir string) (*Pack, error) {
	if fsys == nil {
		return nil, fmt.Errorf("load pack: filesystem is nil")
	}

	cleanDir := cleanBaseDir(dir)
	manifestPath := path.Join(cleanDir, "manifest.json")
	manifestBytes, err := fs.ReadFile(fsys, manifestPath)
	if err != nil {
		return nil, fmt.Errorf("load pack: read %s: %w", manifestPath, err)
	}

	manifest, err := decodeManifestStrict(manifestBytes)
	if err != nil {
		return nil, fmt.Errorf("load pack: decode %s: %w", manifestPath, err)
	}

	if err := validateManifest(manifest); err != nil {
		return nil, fmt.Errorf("load pack: %w", err)
	}

	opsByID := make(map[string]OperationDef, len(manifest.Operations))
	scriptOrder := make([]string, 0, len(manifest.Operations))
	seenScripts := make(map[string]struct{}, len(manifest.Operations))
	for _, op := range manifest.Operations {
		opsByID[op.Name] = cloneOperationDef(op)
		if _, ok := seenScripts[op.Script]; !ok {
			seenScripts[op.Script] = struct{}{}
			scriptOrder = append(scriptOrder, op.Script)
		}
	}

	scriptDigests := make(map[string]string, len(scriptOrder)+1)
	var commonProg *goja.Program
	if manifest.CommonJS != "" {
		cs, err := loadAndCompileScript(fsys, cleanDir, manifest.CommonJS)
		if err != nil {
			return nil, fmt.Errorf("load pack: %w", err)
		}
		commonProg = cs.program
		scriptDigests[manifest.CommonJS] = cs.digest
	}

	scriptPrograms := make([]compiledScript, 0, len(scriptOrder))
	for _, scriptName := range scriptOrder {
		if scriptName == manifest.CommonJS {
			// Already loaded and compiled as common_js; avoid executing twice.
			continue
		}
		cs, err := loadAndCompileScript(fsys, cleanDir, scriptName)
		if err != nil {
			return nil, fmt.Errorf("load pack: %w", err)
		}
		scriptDigests[scriptName] = cs.digest
		scriptPrograms = append(scriptPrograms, cs)
	}

	combined := computeCombinedDigest(manifestBytes, scriptDigests)

	return &Pack{
		manifest:       cloneManifest(manifest),
		operationsByID: opsByID,
		scriptDigests:  scriptDigests,
		commonProgram:  commonProg,
		scriptPrograms: scriptPrograms,
		combinedDigest: combined,
	}, nil
}

// Operation returns the operation definition for name and whether it exists.
func (p *Pack) Operation(name string) (OperationDef, bool) {
	if p == nil {
		return OperationDef{}, false
	}
	op, ok := p.operationsByID[name]
	if !ok {
		return OperationDef{}, false
	}
	return cloneOperationDef(op), true
}

// Operations returns a copy of all operations declared in the manifest.
func (p *Pack) Operations() []OperationDef {
	if p == nil {
		return nil
	}
	out := make([]OperationDef, len(p.manifest.Operations))
	for i, op := range p.manifest.Operations {
		out[i] = cloneOperationDef(op)
	}
	return out
}

// ScriptDigest returns the "sha256:<hex>" digest for script, or "" if unknown.
func (p *Pack) ScriptDigest(script string) string {
	if p == nil {
		return ""
	}
	return p.scriptDigests[script]
}

// CombinedDigest returns the deterministic SHA-256 digest over manifest and all scripts.
func (p *Pack) CombinedDigest() string {
	if p == nil {
		return ""
	}
	return p.combinedDigest
}

// Manifest returns a copy of the pack manifest.
func (p *Pack) Manifest() Manifest {
	if p == nil {
		return Manifest{}
	}
	return cloneManifest(p.manifest)
}

func cleanBaseDir(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "."
	}
	return path.Clean(trimmed)
}

func decodeManifestStrict(data []byte) (Manifest, error) {
	var manifest Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return Manifest{}, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return Manifest{}, fmt.Errorf("unexpected trailing JSON data")
		}
		return Manifest{}, err
	}
	return manifest, nil
}

func validateManifest(m Manifest) error {
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("manifest name must be non-empty")
	}
	if m.CommonJS != "" {
		if err := validateRelativeScriptPath(m.CommonJS); err != nil {
			return fmt.Errorf("invalid common_js path %q: %w", m.CommonJS, err)
		}
	}
	seenOps := make(map[string]struct{}, len(m.Operations))
	for i, op := range m.Operations {
		if strings.TrimSpace(op.Name) == "" {
			return fmt.Errorf("operation[%d]: name must be non-empty", i)
		}
		if _, dup := seenOps[op.Name]; dup {
			return fmt.Errorf("duplicate operation name %q", op.Name)
		}
		seenOps[op.Name] = struct{}{}

		if strings.TrimSpace(op.Script) == "" {
			return fmt.Errorf("operation %q: script must be non-empty", op.Name)
		}
		if err := validateRelativeScriptPath(op.Script); err != nil {
			return fmt.Errorf("operation %q: invalid script path %q: %w", op.Name, op.Script, err)
		}
		switch op.Auth {
		case AuthNone, AuthPool, AuthUser:
		default:
			return fmt.Errorf("operation %q: invalid auth %q (must be none, pool, or user)", op.Name, op.Auth)
		}
	}
	return nil
}

func validateRelativeScriptPath(rel string) error {
	if strings.HasPrefix(rel, "/") || path.IsAbs(rel) {
		return fmt.Errorf("path must be relative")
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("path escapes pack directory")
	}
	return nil
}

func loadAndCompileScript(fsys fs.FS, baseDir, relPath string) (compiledScript, error) {
	fullPath := path.Join(baseDir, path.Clean(relPath))
	srcBytes, err := fs.ReadFile(fsys, fullPath)
	if err != nil {
		return compiledScript{}, fmt.Errorf("read script %s: %w", fullPath, err)
	}
	sum := sha256.Sum256(srcBytes)
	digest := "sha256:" + hex.EncodeToString(sum[:])

	prog, err := goja.Compile(relPath, string(srcBytes), true)
	if err != nil {
		return compiledScript{}, fmt.Errorf("compile script %s: %w", relPath, err)
	}
	return compiledScript{
		name:    relPath,
		digest:  digest,
		program: prog,
	}, nil
}

func computeCombinedDigest(manifestBytes []byte, scriptDigests map[string]string) string {
	h := sha256.New()
	writeLenPrefixed(h, []byte("manifest"))
	writeLenPrefixed(h, manifestBytes)

	names := make([]string, 0, len(scriptDigests))
	for name := range scriptDigests {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		writeLenPrefixed(h, []byte(name))
		writeLenPrefixed(h, []byte(scriptDigests[name]))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func writeLenPrefixed(w io.Writer, data []byte) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(data)))
	_, _ = w.Write(lenBuf[:])
	_, _ = w.Write(data)
}

func cloneOperationDef(op OperationDef) OperationDef {
	out := op
	if op.Params != nil {
		out.Params = append([]ParamDef(nil), op.Params...)
	}
	return out
}

func cloneManifest(m Manifest) Manifest {
	out := m
	if m.Operations != nil {
		out.Operations = make([]OperationDef, len(m.Operations))
		for i, op := range m.Operations {
			out.Operations[i] = cloneOperationDef(op)
		}
	}
	return out
}
