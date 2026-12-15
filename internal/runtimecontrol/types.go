// Package runtimecontrol defines contracts and validation helpers for safe Nginx config checks and PHP extension toggles.
package runtimecontrol

const maxPHPExtensionNameLen = 64

// NginxValidationResult captures the outcome of running `nginx -t` before reloading or restarting Nginx.
type NginxValidationResult struct {
	Valid        bool   `json:"valid"`
	Output       string `json:"output"`
	ErrorFile    string `json:"errorFile,omitempty"`
	ErrorLine    int    `json:"errorLine,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// PHPExtensionInfo describes one extension DLL discovered inside the active PHP ext/ directory.
type PHPExtensionInfo struct {
	Name        string `json:"name"`
	DLLName     string `json:"dllName"`
	Enabled     bool   `json:"enabled"`
	Loaded      bool   `json:"loaded"`
	Recommended bool   `json:"recommended"`
}

// PHPExtensionToggleResult reports the atomic update and `php -m` verification result for one PHP extension.
type PHPExtensionToggleResult struct {
	Name            string `json:"name"`
	Enabled         bool   `json:"enabled"`
	Verified        bool   `json:"verified"`
	RestartRequired bool   `json:"restartRequired"`
	Message         string `json:"message"`
}

// PHPExtensionsResetResult reports the outcome of resetting php.ini extensions to HavenAMP defaults.
type PHPExtensionsResetResult struct {
	EnabledExtensions  []string `json:"enabledExtensions"`
	DisabledExtensions []string `json:"disabledExtensions"`
	Verified           bool     `json:"verified"`
	RestartRequired    bool     `json:"restartRequired"`
	Message            string   `json:"message"`
}

// IsSafeExtensionName validates a canonical PHP extension identifier before matching it against ext/*.dll or php.ini.
// It rejects empty values, path separators, whitespace, and INI control characters.
func IsSafeExtensionName(name string) bool {
	if len(name) == 0 || len(name) > maxPHPExtensionNameLen {
		return false
	}

	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		isSeparator := c == '_' || c == '-'

		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit && !isSeparator {
			return false
		}
	}
	return true
}
