package job

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
)

const filterResultType = "application/vnd.chicken.filter-result-v2"

// Large artifacts never use base64. Only a short failure may use JSON.
func WriteFilterResult(w http.ResponseWriter, result Result, limit int) {
	if result.Error == "" && len(result.Data) > 0 && len(result.Data) <= min(limit, MaxFilter) {
		w.Header().Set("Content-Type", filterResultType)
		w.Header().Set("Content-Length", strconv.Itoa(len(result.Data)))
		w.Header().Set("Chicken-Credits", strconv.FormatInt(result.Credits, 10))
		_, _ = w.Write(result.Data)
		return
	}
	result.Data = nil
	if result.Error == "" || len(result.Error) > MaxLog+1024 {
		result.Error = "invalid signed filter result"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// Allocate exactly the admitted size once. No growable body buffers,
// compression, chunked artifacts or partial success.
func ReadFilterResult(res *http.Response, limit int) Result {
	bad := Result{Error: "invalid signed filter response"}
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Encoding") != "" {
		return bad
	}
	if res.Header.Get("Content-Type") == "application/json" {
		raw, err := Read(res.Body, 7*MaxLog)
		var r Result
		if err != nil || Decode(raw, &r) != nil || r.Error == "" || len(r.Error) > MaxLog+1024 || len(r.Data) != 0 || r.Credits < 0 || r.Credits > 1e9 {
			return bad
		}
		return r
	}
	credits, err := strconv.ParseInt(res.Header.Get("Chicken-Credits"), 10, 64)
	if res.Header.Get("Content-Type") != filterResultType || err != nil || credits < 0 || credits > 1e9 ||
		len(res.TransferEncoding) != 0 || res.ContentLength < 1 || res.ContentLength > int64(min(MaxFilter, limit)) {
		return bad
	}
	data := make([]byte, int(res.ContentLength))
	if _, err := io.ReadFull(res.Body, data); err != nil {
		return bad
	}
	var extra [1]byte
	if n, err := io.ReadFull(res.Body, extra[:]); n != 0 || err != io.EOF {
		return bad
	}
	return Result{Data: data, Credits: credits}
}
