package markdown

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Canvas represents an Obsidian canvas file (.canvas)
type Canvas struct {
	Nodes []CanvasNode `json:"nodes"`
	Edges []CanvasEdge `json:"edges"`
}

// CanvasNode represents a node in a canvas
type CanvasNode struct {
	ID     string  `json:"id"`
	Type   string  `json:"type"` // "text", "file", "link", "group"
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Color  string  `json:"color,omitempty"`
	Text   string  `json:"text,omitempty"`  // For text nodes
	File   string  `json:"file,omitempty"`  // For file nodes
	URL    string  `json:"url,omitempty"`   // For link nodes
	Label  string  `json:"label,omitempty"` // For groups
}

// CanvasEdge represents an edge connecting nodes
type CanvasEdge struct {
	ID       string `json:"id"`
	FromNode string `json:"fromNode"`
	ToNode   string `json:"toNode"`
	FromSide string `json:"fromSide,omitempty"` // "top", "right", "bottom", "left"
	ToSide   string `json:"toSide,omitempty"`
	Color    string `json:"color,omitempty"`
	Label    string `json:"label,omitempty"`
}

// MaxCanvasNodes and MaxCanvasEdges bound what ParseCanvas accepts. Obsidian
// canvases have tens to a few thousand of each; the cap keeps the decoded
// size to a few MB whatever the file holds.
const (
	MaxCanvasNodes = 20_000
	MaxCanvasEdges = 20_000
)

// ParseCanvas decodes a canvas JSON file. It reads the nodes and edges one at
// a time and refuses a canvas with more than MaxCanvasNodes nodes or
// MaxCanvasEdges edges before holding them all.
func ParseCanvas(content []byte) (*Canvas, error) {
	c, err := parseCanvas(content)
	if err != nil {
		var tooMany *canvasTooLargeError
		if errors.As(err, &tooMany) {
			return nil, err
		}
		return nil, fmt.Errorf("invalid canvas JSON: %s", canvasDecodeReason(err))
	}
	return c, nil
}

type canvasTooLargeError struct{ what string }

func (e *canvasTooLargeError) Error() string {
	limit := MaxCanvasNodes
	if e.what == "edges" {
		limit = MaxCanvasEdges
	}
	return fmt.Sprintf("canvas has more than %d %s, which is more than this server reads; split it into smaller canvases", limit, e.what)
}

var errNotCanvas = errors.New("not a canvas")

func parseCanvas(content []byte) (*Canvas, error) {
	dec := json.NewDecoder(bytes.NewReader(content))
	var canvas Canvas
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok == nil { // a bare null, which json.Unmarshal reads as an empty canvas
		if _, err := dec.Token(); err != io.EOF {
			return nil, errNotCanvas
		}
		return &canvas, nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errNotCanvas
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := keyTok.(string)
		switch key {
		case "nodes":
			canvas.Nodes, err = decodeList[CanvasNode](dec, MaxCanvasNodes, "nodes")
		case "edges":
			canvas.Edges, err = decodeList[CanvasEdge](dec, MaxCanvasEdges, "edges")
		default:
			var skip json.RawMessage
			err = dec.Decode(&skip)
		}
		if err != nil {
			return nil, err
		}
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			err = errNotCanvas
		}
		return nil, err
	}
	return &canvas, nil
}

// decodeList reads a JSON array of T, or null, refusing more than limit items.
func decodeList[T any](dec *json.Decoder, limit int, what string) ([]T, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok == nil {
		return nil, nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, &json.UnmarshalTypeError{Value: "non-array", Offset: dec.InputOffset()}
	}
	var out []T
	for dec.More() {
		if len(out) >= limit {
			return nil, &canvasTooLargeError{what: what}
		}
		var item T
		if err := dec.Decode(&item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if _, err := dec.Token(); err != nil { // the closing bracket
		return nil, err
	}
	return out, nil
}

// GetCanvasFiles returns all file references in a canvas
func GetCanvasFiles(canvas *Canvas) []string {
	var files []string
	for _, node := range canvas.Nodes {
		if node.Type == "file" && node.File != "" {
			files = append(files, node.File)
		}
	}
	return files
}

// GetCanvasLinks returns all URL links in a canvas
func GetCanvasLinks(canvas *Canvas) []string {
	var links []string
	for _, node := range canvas.Nodes {
		if node.Type == "link" && node.URL != "" {
			links = append(links, node.URL)
		}
	}
	return links
}

// canvasDecodeReason words a decode error without Go type or field names
// (encoding/json says "CanvasNode.nodes.id"), which mean nothing to a caller.
func canvasDecodeReason(err error) string {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		return fmt.Sprintf("the file is not valid JSON (syntax error at byte %d)", syn.Offset)
	case errors.As(err, &typ):
		return "a value in the canvas has the wrong type (ids, types, text, file, url and label must be strings, positions and sizes numbers, nodes and edges lists)"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "the file ends too early; it is not complete JSON"
	}
	return "the file is not a canvas (expected an object with nodes and edges)"
}
