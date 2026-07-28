package types

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// JSONStringMap is a map[string]string persisted as JSON, implementing sql.Scanner and driver.Valuer.
type JSONStringMap map[string]string

// Value implements driver.Valuer
func (m JSONStringMap) Value() (driver.Value, error) {
	if m == nil {
		return []byte("null"), nil
	}
	b, err := json.Marshal(map[string]string(m))
	if err != nil {
		return nil, err
	}
	return b, nil
}

// Scan implements sql.Scanner
func (m *JSONStringMap) Scan(value interface{}) error {
	if m == nil {
		return fmt.Errorf("JSONStringMap: Scan on nil pointer")
	}
	if value == nil {
		*m = nil
		return nil
	}
	switch v := value.(type) {
	case []byte:
		var tmp map[string]string
		if len(v) == 0 {
			*m = nil
			return nil
		}
		if err := json.Unmarshal(v, &tmp); err != nil {
			return err
		}
		*m = tmp
		return nil
	case string:
		if v == "" {
			*m = nil
			return nil
		}
		var tmp map[string]string
		if err := json.Unmarshal([]byte(v), &tmp); err != nil {
			return err
		}
		*m = tmp
		return nil
	default:
		return fmt.Errorf("JSONStringMap: unsupported Scan type %T", value)
	}
}
