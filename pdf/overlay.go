package pdf

import (
	"encoding/json"
	"errors"
)

// Overlay is the canonical pdf-v1 annotation layer over an external PDF.
type Overlay struct {
	SchemaVersion string                     `json:"schemaVersion,omitempty"`
	Src           Source                     `json:"src,omitempty"`
	Annotations   []Annotation               `json:"annotations,omitempty"`
	FormFields    map[string]json.RawMessage `json:"formFields,omitempty"`
	Redactions    []Redaction                `json:"redactions,omitempty"`
	PageOps       []PageOp                   `json:"pageOps,omitempty"`
	Rev           int                        `json:"rev,omitempty"`
}

type Source struct {
	Kind   string `json:"kind,omitempty"`
	Ref    string `json:"ref,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Pages  int    `json:"pages,omitempty"`
}

type Annotation struct {
	ID   string    `json:"id,omitempty"`
	Page int       `json:"page,omitempty"`
	Type string    `json:"type,omitempty"`
	Rect []float64 `json:"rect,omitempty"`
}

type Redaction struct {
	ID     string    `json:"id,omitempty"`
	Page   int       `json:"page,omitempty"`
	Rect   []float64 `json:"rect,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

type PageOp struct {
	Op    string `json:"op,omitempty"`
	Page  int    `json:"page,omitempty"`
	Value int    `json:"value,omitempty"`
}

// ErrConflict signals an optimistic-concurrency save conflict (mapped to HTTP 409).
var ErrConflict = errors.New("pdf: save conflict")

type SaveRequest struct {
	DocID         string
	Doc           Overlay
	DocJSON       string
	SchemaVersion string
	Rev           int
}

type ExportRequest struct {
	DocID    string
	Kind     string
	Bytes    []byte
	Filename string
	Report   json.RawMessage
}

const (
	ExportKindExport   = "export"
	ExportKindDownload = "download"
	ExportKindPrint    = "print"
	ExportKindRedact   = "redact"
)
