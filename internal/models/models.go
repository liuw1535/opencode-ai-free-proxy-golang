package models

import (
	"encoding/json"
	"strings"
)

// FilterFreeModels keeps only the free-tier model entries in the top-level
// "data" array: entries whose "id" is a string ending in "-free" (e.g.
// "deepseek-v4-flash-free"). Models without the suffix are dropped. If body
// is not valid JSON, or the top-level "data" key is missing or not an array,
// body is returned unchanged. All other top-level keys are preserved.
func FilterFreeModels(body []byte) []byte {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return body
	}
	rawData, ok := parsed["data"]
	if !ok {
		return body
	}
	data, ok := rawData.([]any)
	if !ok {
		return body
	}
	filtered := make([]any, 0, len(data))
	for _, el := range data {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		id, ok := m["id"].(string)
		if !ok {
			continue
		}
		if strings.HasSuffix(id, "-free") {
			filtered = append(filtered, el)
		}
	}
	parsed["data"] = filtered
	out, err := json.Marshal(parsed)
	if err != nil {
		return body
	}
	return out
}
