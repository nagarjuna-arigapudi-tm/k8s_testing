package image

import "encoding/json"

// jsonUnmarshal is a one-line helper used by inspector backends. It
// exists so individual backends don't all need to import encoding/json
// (and so it's obvious when something other than encoding/json is in
// use, which currently isn't and probably shouldn't be).
func jsonUnmarshal(data []byte, v interface{}) error {
	return json.Unmarshal(data, v)
}
