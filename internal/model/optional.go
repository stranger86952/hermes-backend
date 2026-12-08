// File: internal/model/optional.go
package model

import (
	"bytes"
	"encoding/json"
)

// Optional は PATCH などの部分更新において「未指定」「null」「値あり」を厳密に区別する型。
type Optional[T any] struct {
	Set   bool
	Null  bool
	Value T
}

func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Null = true
		return nil
	}
	o.Null = false
	return json.Unmarshal(data, &o.Value)
}