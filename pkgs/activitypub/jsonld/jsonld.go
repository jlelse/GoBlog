// Package jsonld provides JSON-LD context handling for ActivityPub objects
package jsonld

import (
	"bytes"
	"encoding/json/v2"

	"go.goblog.app/app/pkgs/bufferpool"
)

// IRI represents an IRI in JSON-LD context
type IRI string

// ContextBuilder helps build JSON-LD contexts
type ContextBuilder struct {
	contexts []IRI
}

// WithContext creates a new ContextBuilder with the given contexts
func WithContext(contexts ...IRI) *ContextBuilder {
	return &ContextBuilder{contexts: contexts}
}

// Marshal marshals an object with the configured contexts
func (cb *ContextBuilder) Marshal(obj any) ([]byte, error) {
	objBuf := bufferpool.Get()
	defer bufferpool.Put(objBuf)
	if err := json.MarshalWrite(objBuf, obj); err != nil {
		return nil, err
	}
	objData := bytes.TrimPrefix(objBuf.Bytes(), []byte("{"))

	ctxData, err := json.Marshal(cb.contexts)
	if err != nil {
		return nil, err
	}

	// Build the output manually to preserve field order
	// Start with {"@context": and the marshaled context
	base := []byte(`{"@context":`)
	result := make([]byte, 0, len(base)+len(ctxData)+len(objData)+1) // +1 for possible comma
	result = append(result, base...)
	result = append(result, ctxData...)

	// Append a comma and the rest of the object
	if len(objData) > 0 && objData[0] != '}' {
		result = append(result, ',')
	}
	result = append(result, objData...)

	return result, nil
}
