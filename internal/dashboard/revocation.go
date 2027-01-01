package dashboard

import "github.com/zeeplabs/zeep-orbit/internal/realtime"

// SetRevoker tells realtime about every change that takes access away.
func (h *Handler) SetRevoker(r realtime.Revoker) { h.revoker = r }

// revoke returns the Revoker to notify after such a change has committed.
func (h *Handler) revoke() realtime.Revoker {
	if h.revoker == nil {
		return realtime.NopRevoker{}
	}
	return h.revoker
}
