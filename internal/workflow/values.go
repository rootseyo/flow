package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	MaxInputBytes  = 64 << 10
	maxOutputBytes = 64 << 10
	maxStoredBytes = 512 << 10
	maxJSONDepth   = 32
	maxJSONValues  = 8192
)

var (
	errJSONLimit  = errors.New("JSON depth or size limit exceeded")
	errJSONValue  = errors.New("unsupported JSON value")
	errExpression = errors.New("expression_failed")
	errOutput     = errors.New("invalid_node_output")
)

func decodeJSON(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, errJSONValue
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	remaining := maxJSONValues
	_, err = jsonValue(value, 0, &remaining, false)
	return value, err
}

func asCELValue(data []byte) (any, error) {
	value, err := decodeJSON(data)
	if err != nil {
		return nil, err
	}
	remaining := maxJSONValues
	return jsonValue(value, 0, &remaining, true)
}

// storable encodes a node output, or reports false when it is too large or
// later steps could not read it back. Such an output must never reach the
// checkpoint: the save would fail and the step's effect would be repeated.
func storable(value any, stored int) (json.RawMessage, bool) {
	output, err := json.Marshal(value)
	if err != nil || len(output) > maxOutputBytes || len(output)+stored > maxStoredBytes {
		return nil, false
	}
	if _, err := asCELValue(output); err != nil {
		return nil, false
	}
	return output, true
}

// ValidOutput reports whether an action may return value as its output.
func ValidOutput(value any) bool {
	_, ok := storable(value, 0)
	return ok
}

func jsonValue(value any, depth int, remaining *int, normalize bool) (any, error) {
	*remaining--
	if depth > maxJSONDepth || *remaining < 0 {
		return nil, errJSONLimit
	}
	switch v := value.(type) {
	case json.Number:
		number, err := celNumber(v)
		if err != nil {
			return nil, err
		}
		if normalize {
			return number, nil
		}
	case string:
		if strings.ContainsRune(v, 0) {
			return nil, errJSONValue
		}
	case map[string]any:
		for key, item := range v {
			if strings.ContainsRune(key, 0) {
				return nil, errJSONValue
			}
			item, err := jsonValue(item, depth+1, remaining, normalize)
			if err != nil {
				return nil, err
			}
			if normalize {
				v[key] = item
			}
		}
	case []any:
		for i, item := range v {
			item, err := jsonValue(item, depth+1, remaining, normalize)
			if err != nil {
				return nil, err
			}
			if normalize {
				v[i] = item
			}
		}
	}
	return value, nil
}

func celNumber(number json.Number) (any, error) {
	if value, err := number.Int64(); err == nil {
		return value, nil
	}
	if !strings.ContainsAny(string(number), ".eE") {
		value, err := strconv.ParseUint(string(number), 10, 64)
		if err != nil {
			return nil, errJSONValue
		}
		return value, nil
	}
	value, err := number.Float64()
	if err != nil || math.IsInf(value, 0) {
		return nil, errJSONValue
	}
	return value, nil
}

// Limit the tree before materializing a CEL result, then enforce the serialized size.
type outputBudget struct{ bytes, values int }

func newOutputBudget() *outputBudget {
	return &outputBudget{bytes: maxOutputBytes, values: maxJSONValues}
}

func (b *outputBudget) takeString(value string) bool {
	b.bytes -= len(value)
	return b.bytes >= 0 && !strings.ContainsRune(value, 0) && utf8.ValidString(value)
}

func (b *outputBudget) convert(value ref.Val, depth int) (any, error) {
	b.values--
	if depth > maxJSONDepth || b.values < 0 {
		return nil, errOutput
	}
	switch v := value.(type) {
	case types.Null:
		return nil, nil
	case types.Bool:
		return bool(v), nil
	case types.String:
		if b.takeString(string(v)) {
			return string(v), nil
		}
	case types.Int:
		return int64(v), nil
	case types.Uint:
		return uint64(v), nil
	case types.Double:
		n := float64(v)
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return n, nil
		}
	case traits.Lister:
		items := []any{}
		for it := v.Iterator(); it.HasNext() == types.True; {
			item, err := b.convert(it.Next(), depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		return items, nil
	case traits.Mapper:
		items := map[string]any{}
		for it := v.Iterator(); it.HasNext() == types.True; {
			key, ok := it.Next().(types.String)
			if !ok || !b.takeString(string(key)) {
				return nil, errOutput
			}
			item, err := b.convert(v.Get(key), depth+1)
			if err != nil {
				return nil, err
			}
			items[string(key)] = item
		}
		return items, nil
	}
	return nil, errOutput
}
