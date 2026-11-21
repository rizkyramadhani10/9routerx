// 9RouterX — derived from the work of https://github.com/yanstd888/ — port and modifications by the maintainers — https://t.me/aiclub_id
package executor

import (
	"net/http"
)

// ForwardZai forwards to Z.ai (z.ai / bigmodel.cn). When the connection
// carries a ZCode start-plan JWT, it delegates to ForwardZcode (which speaks
// the zcode.z.ai Messages gateway) and translates the OpenAI body if needed.
func ForwardZai(w http.ResponseWriter, req *Request) error {
	if zcodeConnString(req.ConnData, "zcodeJwtToken") != "" {
		if !zedBodyIsClaude(req.Body) {
			req.Body = EnsureClaudeMessagesFor(req.Body, "zcode", req.ModelName)
		}
		return ForwardZcode(w, req)
	}
	return ForwardOpenAI(w, req)
}
