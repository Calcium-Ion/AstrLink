package clientupdates

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// decodeJSON reads one strict JSON value, keeping numbers as json.Number.
func decodeJSON(text string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("trailing characters")
		}
		return nil, err
	}
	return value, nil
}
