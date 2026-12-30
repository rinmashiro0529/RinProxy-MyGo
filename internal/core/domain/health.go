package domain

// HealthInfo describes the local core, not connectivity to a remote service.
type HealthInfo struct {
	Status    string `json:"status"`
	CheckedAt string `json:"checkedAt"`
}
