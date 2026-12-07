package inertia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
var maxSafeInteger = big.NewInt(1<<53 - 1)

// preserveBigIntegers re-encodes props, replacing integers that JavaScript
// cannot hold exactly with {"$bigint": "<digits>"} markers.
func preserveBigIntegers(marshal func(any) ([]byte, error), props map[string]any) (map[string]any, error) {
	b, err := marshal(props)
	if err != nil {
		return nil, fmt.Errorf("inertia: encode props: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("inertia: decode props: %w", err)
	}
	for k, v := range out {
		out[k] = markBigIntegers(v)
	}
	return out, nil
}

func markBigIntegers(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			v[k] = markBigIntegers(e)
		}
	case []any:
		for i, e := range v {
			v[i] = markBigIntegers(e)
		}
	case json.Number:
		s := string(v)
		if strings.ContainsAny(s, ".eE") {
			return v
		}
		n, ok := new(big.Int).SetString(s, 10)
		if ok && new(big.Int).Abs(n).Cmp(maxSafeInteger) > 0 {
			return map[string]any{"$bigint": s}
		}
	}
	return v
}
