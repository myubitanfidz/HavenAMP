//go:build windows

package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPatchProjectMailEnvPreservesNonMailKeysAndComments(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")

	initial := "# Keep this top comment\r\n" +
		"APP_NAME=HavenApp\r\n" +
		"APP_KEY=base64:KEEPME==\r\n" +
		"\r\n" +
		"# Database section\r\n" +
		"DB_CONNECTION=mysql\r\n" +
		"DB_HOST=127.0.0.1\r\n" +
		"DB_PORT=3306\r\n" +
		"DB_DATABASE=haven_db\r\n" +
		"\r\n" +
		"# Mail section\r\n" +
		"MAIL_MAILER=log\r\n" +
		"# MAIL_HOST=smtp.mailtrap.io\r\n" +
		"MAIL_PORT=2525\r\n" +
		"MAIL_USERNAME=olduser\r\n" +
		"MAIL_PASSWORD=oldpass\r\n"
	if err := os.WriteFile(envPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	if err := PatchProjectMailEnv(envPath, 1026); err != nil {
		t.Fatalf("PatchProjectMailEnv: %v", err)
	}

	raw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	got := string(raw)

	for _, want := range []string{
		"# Keep this top comment\r\n",
		"APP_KEY=base64:KEEPME==\r\n",
		"# Database section\r\n",
		"DB_DATABASE=haven_db\r\n",
		"# Mail section\r\n",
		"MAIL_MAILER=smtp\r\n",
		"MAIL_HOST=127.0.0.1\r\n",
		"MAIL_PORT=1026\r\n",
		"MAIL_USERNAME=null\r\n",
		"MAIL_PASSWORD=null\r\n",
		"MAIL_ENCRYPTION=null\r\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf(".env missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "# MAIL_HOST=") {
		t.Fatalf("commented MAIL_HOST should be uncommented:\n%s", got)
	}
}

func TestPatchProjectMailEnvSeedFromExampleAppendAndValidation(t *testing.T) {
	dir := t.TempDir()
	examplePath := filepath.Join(dir, ".env.example")
	envPath := filepath.Join(dir, ".env")

	if err := os.WriteFile(examplePath, []byte("APP_KEY=base64:SEEDED==\nDB_CONNECTION=mysql\n"), 0o644); err != nil {
		t.Fatalf("write .env.example: %v", err)
	}

	if err := PatchProjectMailEnv(envPath, 0); err != nil {
		t.Fatalf("PatchProjectMailEnv(seed default port): %v", err)
	}

	raw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read seeded .env: %v", err)
	}
	got := string(raw)
	for _, want := range []string{
		"APP_KEY=base64:SEEDED==",
		"DB_CONNECTION=mysql",
		"MAIL_MAILER=smtp",
		"MAIL_HOST=127.0.0.1",
		"MAIL_PORT=1025",
		"MAIL_USERNAME=null",
		"MAIL_PASSWORD=null",
		"MAIL_ENCRYPTION=null",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("seeded .env missing %q:\n%s", want, got)
		}
	}

	if err := PatchProjectMailEnv("", 1025); err == nil {
		t.Fatalf("expected error for empty envPath")
	}
	if err := PatchProjectMailEnv(envPath, 70000); err == nil {
		t.Fatalf("expected error for invalid port > 65535")
	}
}

func TestPatchProjectFullEnvAndReadEnvKey(t *testing.T) {
	dir := t.TempDir()
	examplePath := filepath.Join(dir, ".env.example")
	envPath := filepath.Join(dir, ".env")

	example := "# Project Header\r\n" +
		"APP_NAME=MyApp\r\n" +
		"APP_KEY=base64:CUSTOMKEY==\r\n" +
		"APP_URL=http://localhost\r\n" +
		"CUSTOM_API_TOKEN=\"secret-token\"\r\n" +
		"\r\n" +
		"DB_CONNECTION=sqlite\r\n" +
		"# DB_HOST=127.0.0.1\r\n" +
		"DB_HOST=10.0.0.1\r\n" +
		"# DB_PORT=3306\r\n" +
		"# DB_DATABASE=laravel\r\n" +
		"# DB_USERNAME=root\r\n" +
		"# DB_PASSWORD=\r\n" +
		"\r\n" +
		"MAIL_MAILER=log\r\n" +
		"MAIL_HOST=127.0.0.1\r\n" +
		"MAIL_PORT=2525\r\n"
	if err := os.WriteFile(examplePath, []byte(example), 0o644); err != nil {
		t.Fatalf("write .env.example: %v", err)
	}

	if val, ok, err := ReadEnvKey(envPath, "CUSTOM_API_TOKEN"); err != nil || !ok || val != "secret-token" {
		t.Fatalf("ReadEnvKey from .env.example failed: val=%q ok=%v err=%v", val, ok, err)
	}
	if val, ok, err := ReadEnvKey(envPath, "DB_DATABASE"); err != nil || ok || val != "" {
		t.Fatalf("ReadEnvKey should ignore commented DB_DATABASE: val=%q ok=%v err=%v", val, ok, err)
	}

	err := PatchProjectFullEnv(envPath, FullEnvParams{
		AppURL:       "https://toko.test",
		DBConnection: "mysql",
		DBHost:       "127.0.0.1",
		DBPort:       3307,
		DBDatabase:   "toko",
		DBUsername:   "root",
		DBPassword:   "",
		MailSMTPPort: 1028,
	})
	if err != nil {
		t.Fatalf("PatchProjectFullEnv: %v", err)
	}

	raw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	got := string(raw)

	for _, want := range []string{
		"# Project Header\r\n",
		"APP_KEY=base64:CUSTOMKEY==\r\n",
		"CUSTOM_API_TOKEN=\"secret-token\"\r\n",
		"APP_URL=https://toko.test\r\n",
		"DB_CONNECTION=mysql\r\n",
		"DB_HOST=127.0.0.1\r\n",
		"DB_PORT=3307\r\n",
		"DB_DATABASE=toko\r\n",
		"DB_USERNAME=root\r\n",
		"DB_PASSWORD=\r\n",
		"MAIL_MAILER=smtp\r\n",
		"MAIL_HOST=127.0.0.1\r\n",
		"MAIL_PORT=1028\r\n",
		"MAIL_USERNAME=null\r\n",
		"MAIL_PASSWORD=null\r\n",
		"MAIL_ENCRYPTION=null\r\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf(".env missing %q:\n%s", want, got)
		}
	}
	if count := strings.Count(got, "\nDB_HOST="); count != 1 {
		t.Fatalf("expected exactly 1 active DB_HOST line (commented line preserved), got %d:\n%s", count, got)
	}

	if err := PatchProjectFullEnv(envPath, FullEnvParams{DBPort: 70000}); err == nil {
		t.Fatalf("expected error for invalid DBPort > 65535")
	}
	if err := PatchProjectFullEnv(envPath, FullEnvParams{MailSMTPPort: 70000}); err == nil {
		t.Fatalf("expected error for invalid MailSMTPPort > 65535")
	}
}
