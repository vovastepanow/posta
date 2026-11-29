package web

import "posta/internal/jx"

// Publication requests carry optional objects either as JSON form strings
// or directly in a JSON body. Queue edits use the same decoding contract.
func publishOptionalObject(value any, invalidMessage string) (jx.M, error) {
	switch v := value.(type) {
	case string:
		if v != "" {
			obj := jx.Unmarshal([]byte(v))
			if obj == nil {
				return nil, fail(400, invalidMessage)
			}
			return obj, nil
		}
	case jx.M:
		return v, nil
	}
	return nil, nil
}

func publishMediaKinds(items []jx.M) []string {
	kinds := make([]string, 0, len(items))
	for _, item := range items {
		kinds = append(kinds, jx.Str(item, "kind"))
	}
	return kinds
}
