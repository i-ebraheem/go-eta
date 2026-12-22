package eta

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Serialize returns the ETA canonical form of one document's JSON, following
// the SDK page "Document Serialization Approach":
//
//   - Property names are upper-cased (culture invariant) and double-quoted.
//   - Simple values are double-quoted and taken exactly as written in the
//     input (0.0 stays 0.0), so numbers keep their literal JSON text.
//   - Objects emit each property's name followed by its serialized value,
//     in document order, with no delimiters.
//   - An array property emits its name once, then the name again before
//     every element.
//   - The root "signatures" property is excluded (it is added after signing).
//
// Strings are written JSON-escaped (\" and \\) with non-ASCII kept as UTF-8,
// as JSON stores them; the SDK notes JSON needs no extra quote escaping.
func Serialize(doc []byte) (string, error) {
	doc = bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf"))
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	root, err := parseNode(dec)
	if err != nil {
		return "", fmt.Errorf("serialize: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", fmt.Errorf("serialize: trailing data")
	}
	var b strings.Builder
	writeNode(&b, root, true)
	return b.String(), nil
}

// node is an order-preserving JSON value.
type node struct {
	keys  []string // object keys in document order
	vals  []*node  // object values (parallel to keys) or array items
	isObj bool
	isArr bool
	lit   string // scalar text
}

func parseNode(dec *json.Decoder) (*node, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		n := &node{isObj: t == '{', isArr: t == '['}
		for dec.More() {
			if n.isObj {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, kt.(string))
			}
			v, err := parseNode(dec)
			if err != nil {
				return nil, err
			}
			n.vals = append(n.vals, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return n, nil
	case string:
		return &node{lit: t}, nil
	case json.Number:
		return &node{lit: t.String()}, nil
	case bool:
		return &node{lit: fmt.Sprint(t)}, nil
	default: // null: not used in documents; rendered as an empty value
		return &node{}, nil
	}
}

func writeNode(b *strings.Builder, n *node, root bool) {
	switch {
	case n.isObj:
		for i, k := range n.keys {
			if root && strings.EqualFold(k, "signatures") {
				continue
			}
			name := quote(strings.ToUpper(k))
			b.WriteString(name)
			v := n.vals[i]
			if v.isArr {
				for _, item := range v.vals {
					b.WriteString(name)
					writeNode(b, item, false)
				}
				continue
			}
			writeNode(b, v, false)
		}
	case n.isArr:
		for _, item := range n.vals {
			writeNode(b, item, false)
		}
	default:
		b.WriteString(quote(n.lit))
	}
}

func quote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}
