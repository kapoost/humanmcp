package v2

import sdk "github.com/modelcontextprotocol/go-sdk/mcp"

// isOwnerCall reports whether the request carries kapoost's own token —
// not a session token, not a friend token.
func isOwnerCall(src Source, req *sdk.CallToolRequest) bool {
	if req == nil || req.Extra == nil {
		return false
	}
	id, _, ok := src.AuthorizeRequestByHeaders(req.Extra.Header)
	return ok && id == ownerSlug
}
