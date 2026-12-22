package runtimecontrol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRuntimeControlJSONContract(t *testing.T) {
	t.Parallel()

	nginxRes := NginxValidationResult{
		Valid:        false,
		Output:       "nginx: [emerg] unexpected end of file",
		ErrorFile:    `C:\HavenAMP\runtime\nginx\conf\sites\app.conf`,
		ErrorLine:    18,
		ErrorMessage: "unexpected end of file",
	}
	rawNginx, err := json.Marshal(nginxRes)
	if err != nil {
		t.Fatalf("json.Marshal(NginxValidationResult) failed: %v", err)
	}
	for _, token := range []string{`"valid":false`, `"errorFile":`, `"errorLine":18`, `"errorMessage":"unexpected end of file"`} {
		if !strings.Contains(string(rawNginx), token) {
			t.Errorf("NginxValidationResult JSON missing %s; got %s", token, string(rawNginx))
		}
	}
}
