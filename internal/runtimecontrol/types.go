// Package runtimecontrol defines contracts and validation helpers for safe Nginx config checks.
package runtimecontrol

// NginxValidationResult captures the outcome of running `nginx -t` before reloading or restarting Nginx.
type NginxValidationResult struct {
	Valid        bool   `json:"valid"`
	Output       string `json:"output"`
	ErrorFile    string `json:"errorFile,omitempty"`
	ErrorLine    int    `json:"errorLine,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}
