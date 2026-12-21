//go:build windows

package db

import (
    "context"
    "fmt"
    "io"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "testing"
)

func TestMain(m *testing.M) {
    if scenario := os.Getenv("HAVENAMP_MYSQL_CLONE_SCENARIO"); scenario != "" {
        runFakeMySQLCloneBinary(scenario)
        return
    }
    if outPath := os.Getenv("HAVENAMP_MYSQL_HELPER_ARGS_FILE"); outPath != "" {
        _ = os.WriteFile(outPath, []byte(strings.Join(os.Args[1:], "\n")), 0o644)
        os.Exit(0)
    }
    os.Exit(m.Run())
}

func runFakeMySQLCloneBinary(scenario string) {
    exeName := strings.ToLower(os.Getenv("HAVENAMP_MYSQL_CLONE_ROLE"))
    if exeName == "" {
        exeName = strings.ToLower(filepath.Base(os.Args[0]))
    }
    logPath := os.Getenv("HAVENAMP_MYSQL_CLONE_LOG")
    if logPath != "" {
        if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
            _, _ = fmt.Fprintf(f, "%s|%s\n", exeName, strings.Join(os.Args[1:], " "))
            _ = f.Close()
        }
    }

    if strings.Contains(exeName, "mysqldump") {
        switch scenario {
        case "dump_fail":
            _, _ = os.Stdout.WriteString("-- partial dump\nCREATE TABLE t1 (id INT);\n")
            _, _ = os.Stderr.WriteString("mysqldump: simulated stream error")
            os.Exit(2)
        case "stderr_flood":
            // Emit 192 KB to stderr to verify bounded capture (64 KB cap).
            _, _ = os.Stderr.WriteString(strings.Repeat("E", 192*1024))
            os.Exit(2)
        case "mysql_fail":
            _, _ = os.Stdout.WriteString(strings.Repeat("-- padding payload line\n", 128))
            os.Exit(0)
        default:
            _, _ = os.Stdout.WriteString("-- streamed dump payload\nCREATE TABLE items (id INT);\nINSERT INTO bin_items VALUES (1, 0xDEADBEEF);\n")
            os.Exit(0)
        }
    }

    // Fake mysql.exe: check if invoked with -e <query/stmt>
    sqlArg := ""
    for i := 1; i < len(os.Args)-1; i++ {
        if os.Args[i] == "-e" {
            sqlArg = os.Args[i+1]
            break
        }
    }
    if sqlArg != "" {
        if strings.Contains(sqlArg, "information_schema.SCHEMATA") {
            switch scenario {
            case "target_exists":
                _, _ = os.Stdout.WriteString("app_db\tutf8mb4\tutf8mb4_unicode_ci\napp_db_copy\tutf8mb4\tutf8mb4_unicode_ci\n")
            case "dump_fail":
                _, _ = os.Stdout.WriteString("app_db\t\t\n")
            default:
                _, _ = os.Stdout.WriteString("app_db\tutf8mb4\tutf8mb4_0900_ai_ci\n")
            }
            os.Exit(0)
        }
        os.Exit(0)
    }

    // Streaming import invocation (no -e)
    data, _ := io.ReadAll(os.Stdin)
    if outPath := os.Getenv("HAVENAMP_MYSQL_CLONE_STDIN_OUT"); outPath != "" {
        _ = os.WriteFile(outPath, data, 0o644)
    }
    if scenario == "mysql_fail" {
        _, _ = os.Stderr.WriteString("ERROR 1064 (42000): simulated import failure")
        os.Exit(1)
    }
    os.Exit(0)
}

func TestValidateDatabaseNameSafety(t *testing.T) {
    validNames := []string{"laravel_havenamp", "uks_digital_2026", "app1"}
    for _, name := range validNames {
        if err := ValidateDatabaseName(name); err != nil {
            t.Fatalf("nama database valid %q seharusnya lolos, dapat: %v", name, err)
        }
    }

    invalidNames := []string{
        "",
        "mysql",
        "information_schema",
        "performance_schema",
        "sys",
        "db-pakai-dash",
        "db; DROP DATABASE other;",
        "spasi nama",
        "`quoted`",
    }
    for _, name := range invalidNames {
        if err := ValidateDatabaseName(name); err == nil {
            t.Fatalf("nama database tidak aman/sistem %q seharusnya ditolak", name)
        }
    }
}

func TestParseDatabaseListOutput(t *testing.T) {
    sample := "laravel_app\t14\t2.45\r\nuks_digital\t0\t0.00\r\n"
    parsed := parseDatabaseListOutput(sample)

    if len(parsed) != 2 {
        t.Fatalf("jumlah database seharusnya 2, dapat %d", len(parsed))
    }
    if parsed[0].Name != "laravel_app" || parsed[0].Tables != 14 || parsed[0].SizeMB != 2.45 {
        t.Fatalf("baris 1 tidak sesuai: %+v", parsed[0])
    }
    if parsed[1].Name != "uks_digital" || parsed[1].Tables != 0 || parsed[1].SizeMB != 0 {
        t.Fatalf("baris 2 tidak sesuai: %+v", parsed[1])
    }
}

func TestImportSQLValidatesInputBeforeRunningBinary(t *testing.T) {
    mgr := NewMySQLManager(MySQLManagerConfig{MySQLBinDir: t.TempDir()})

    txtFile := filepath.Join(t.TempDir(), "notes.txt")
    if err := os.WriteFile(txtFile, []byte("SELECT 1;"), 0o644); err != nil {
        t.Fatalf("gagal membuat file uji: %v", err)
    }

    if err := mgr.ImportSQL(context.Background(), "laravel_app", txtFile); err == nil {
        t.Fatalf("ImportSQL seharusnya menolak ekstensi selain .sql")
    }
    if err := mgr.ImportSQL(context.Background(), "mysql", txtFile); err == nil {
        t.Fatalf("ImportSQL seharusnya menolak database sistem mysql")
    }

    for _, badOut := range []string{"", "   ", filepath.Join(t.TempDir(), "dump.txt"), filepath.Join(t.TempDir(), "payload.exe")} {
        if err := mgr.ExportSQL(context.Background(), "laravel_app", badOut); err == nil {
            t.Fatalf("ExportSQL seharusnya menolak path ekspor %q", badOut)
        }
    }
}

func TestCreateDatabaseIfNotExists(t *testing.T) {
    binDir := t.TempDir()
    mgr := NewMySQLManager(MySQLManagerConfig{MySQLBinDir: binDir})

    for _, invalid := range []string{"", "mysql", "information_schema", "bad-name", "app; DROP TABLE x"} {
        if err := mgr.CreateDatabaseIfNotExists(context.Background(), invalid); err == nil {
            t.Fatalf("CreateDatabaseIfNotExists seharusnya menolak nama %q", invalid)
        }
    }

    // Without mysql.exe, should return missing binary error.
    if err := mgr.CreateDatabaseIfNotExists(context.Background(), "laravel_app"); err == nil {
        t.Fatalf("seharusnya gagal jika mysql.exe tidak ada")
    }

    // Copy current test executable as fake mysql.exe to verify exact CLI args.
    selfExe, err := os.Executable()
    if err != nil {
        t.Fatalf("os.Executable gagal: %v", err)
    }
    src, err := os.Open(selfExe)
    if err != nil {
        t.Fatalf("buka executable gagal: %v", err)
    }
    defer func() { _ = src.Close() }()

    fakeMySQL := filepath.Join(binDir, "mysql.exe")
    dst, err := os.OpenFile(fakeMySQL, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
    if err != nil {
        t.Fatalf("buat fake mysql.exe gagal: %v", err)
    }
    if _, err := io.Copy(dst, src); err != nil {
        _ = dst.Close()
        t.Fatalf("salin fake mysql.exe gagal: %v", err)
    }
    if err := dst.Close(); err != nil {
        t.Fatalf("tutup fake mysql.exe gagal: %v", err)
    }

    argsOut := filepath.Join(t.TempDir(), "args.txt")
    t.Setenv("HAVENAMP_MYSQL_HELPER_ARGS_FILE", argsOut)

    if err := mgr.CreateDatabaseIfNotExists(context.Background(), "toko_online"); err != nil {
        t.Fatalf("CreateDatabaseIfNotExists gagal: %v", err)
    }

    rawArgs, err := os.ReadFile(argsOut)
    if err != nil {
        t.Fatalf("gagal membaca output argumen helper: %v", err)
    }
    wantSQL := "CREATE DATABASE IF NOT EXISTS `toko_online` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"
    if !strings.Contains(string(rawArgs), wantSQL) {
        t.Fatalf("argumen SQL tidak sesuai.\ndapat:\n%s\nharap memuat:\n%s", string(rawArgs), wantSQL)
    }
    if !strings.Contains(string(rawArgs), "--ssl-mode=DISABLED") {
        t.Fatalf("argumen CLI MySQL seharusnya menyertakan --ssl-mode=DISABLED, dapat:\n%s", string(rawArgs))
    }
}

func setupFakeCloneManager(t *testing.T) (*MySQLManager, string) {
    t.Helper()
    binDir := t.TempDir()
    selfExe, err := os.Executable()
    if err != nil {
        t.Fatalf("os.Executable gagal: %v", err)
    }
    for _, name := range []string{"mysql.exe", "mysqldump.exe"} {
        if err := os.WriteFile(filepath.Join(binDir, name), []byte{}, 0o644); err != nil {
            t.Fatalf("buat stub %s gagal: %v", name, err)
        }
    }
    mgr := NewMySQLManager(MySQLManagerConfig{MySQLBinDir: binDir})
    mgr.cmdContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
        cmd := exec.CommandContext(ctx, selfExe, args...)
        cmd.Env = append(os.Environ(), "HAVENAMP_MYSQL_CLONE_ROLE="+strings.ToLower(filepath.Base(name)))
        return cmd
    }
    return mgr, binDir
}

func TestValidateDatabaseNameCaseAndLength(t *testing.T) {
    for _, sysName := range []string{"MYSQL", "INFORMATION_SCHEMA", "Performance_Schema", "SYS"} {
        if err := ValidateDatabaseName(sysName); err == nil {
            t.Fatalf("database sistem %q seharusnya ditolak case-insensitive", sysName)
        }
    }
    if err := ValidateDatabaseName(strings.Repeat("a", 65)); err == nil {
        t.Fatalf("nama >64 karakter seharusnya ditolak")
    }
    if err := ValidateDatabaseName(strings.Repeat("a", 64)); err != nil {
        t.Fatalf("nama 64 karakter seharusnya valid, dapat: %v", err)
    }
}

func TestCloneDatabaseStreamingValidation(t *testing.T) {
    mgr := NewMySQLManager(MySQLManagerConfig{MySQLBinDir: t.TempDir()})
    cases := []struct {
        src string
        dst string
    }{
        {"", "app_copy"},
        {"app_db", ""},
        {"mysql", "app_copy"},
        {"app_db", "sys"},
        {"app_db", "INFORMATION_SCHEMA"},
        {"app-bad", "app_copy"},
        {"app_db", "app;DROP"},
        {"app_db", "app_db"},
        {"app_db", "APP_DB"},
    }
    for _, tc := range cases {
        if err := mgr.CloneDatabaseStreaming(context.Background(), tc.src, tc.dst); err == nil {
            t.Fatalf("CloneDatabaseStreaming(%q, %q) seharusnya gagal", tc.src, tc.dst)
        }
    }
}

func TestCloneDatabaseStreamingSuccessAndCharset(t *testing.T) {
    mgr, binDir := setupFakeCloneManager(t)

    logPath := filepath.Join(t.TempDir(), "clone.log")
    stdinOut := filepath.Join(t.TempDir(), "streamed.payload")
    t.Setenv("HAVENAMP_MYSQL_CLONE_SCENARIO", "success")
    t.Setenv("HAVENAMP_MYSQL_CLONE_LOG", logPath)
    t.Setenv("HAVENAMP_MYSQL_CLONE_STDIN_OUT", stdinOut)

    if err := mgr.CloneDatabaseStreaming(context.Background(), "app_db", "app_db_copy"); err != nil {
        t.Fatalf("CloneDatabaseStreaming sukses gagal: %v", err)
    }

    logBytes, err := os.ReadFile(logPath)
    if err != nil {
        t.Fatalf("gagal membaca log eksekusi: %v", err)
    }
    logText := string(logBytes)

    if !strings.Contains(logText, "CREATE DATABASE `app_db_copy` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;") {
        t.Fatalf("CREATE DATABASE harus memakai charset/collation sumber, log:\n%s", logText)
    }
    for _, flag := range []string{
        "--single-transaction",
        "--routines",
        "--triggers",
        "--events",
        "--no-create-db",
        "--default-character-set=utf8mb4",
    } {
        if !strings.Contains(logText, flag) {
            t.Fatalf("argumen mysqldump kurang %s, log:\n%s", flag, logText)
        }
    }
    if strings.Contains(logText, "DROP DATABASE") {
        t.Fatalf("tidak boleh ada rollback DROP DATABASE saat sukses, log:\n%s", logText)
    }

    streamed, err := os.ReadFile(stdinOut)
    if err != nil {
        t.Fatalf("gagal membaca payload stdin mysql: %v", err)
    }
    if !strings.Contains(string(streamed), "CREATE TABLE items (id INT);") {
        t.Fatalf("payload streaming ke stdin mysql tidak cocok: %q", string(streamed))
    }

    // Pastikan tidak ada file .sql sementara dibuat di binDir.
    entries, err := os.ReadDir(binDir)
    if err != nil {
        t.Fatalf("ReadDir binDir: %v", err)
    }
    for _, e := range entries {
        if strings.HasSuffix(strings.ToLower(e.Name()), ".sql") {
            t.Fatalf("ditemukan file .sql sementara %s di disk", e.Name())
        }
    }
}

func TestCloneDatabaseStreamingRejectsExistingTarget(t *testing.T) {
    mgr, _ := setupFakeCloneManager(t)

    logPath := filepath.Join(t.TempDir(), "clone.log")
    t.Setenv("HAVENAMP_MYSQL_CLONE_SCENARIO", "target_exists")
    t.Setenv("HAVENAMP_MYSQL_CLONE_LOG", logPath)

    err := mgr.CloneDatabaseStreaming(context.Background(), "app_db", "app_db_copy")
    if err == nil || !strings.Contains(err.Error(), "sudah ada") {
        t.Fatalf("target sudah ada seharusnya ditolak, dapat: %v", err)
    }

    logBytes, err := os.ReadFile(logPath)
    if err != nil {
        t.Fatalf("gagal membaca log: %v", err)
    }
    logText := string(logBytes)
    if strings.Contains(logText, "CREATE DATABASE") || strings.Contains(logText, "mysqldump") || strings.Contains(logText, "DROP DATABASE") {
        t.Fatalf("tidak boleh mengeksekusi CREATE/dump/DROP saat target sudah ada, log:\n%s", logText)
    }
}

func TestCloneDatabaseStreamingRollbackOnDumpFailure(t *testing.T) {
    mgr, _ := setupFakeCloneManager(t)

    logPath := filepath.Join(t.TempDir(), "clone.log")
    t.Setenv("HAVENAMP_MYSQL_CLONE_SCENARIO", "dump_fail")
    t.Setenv("HAVENAMP_MYSQL_CLONE_LOG", logPath)

    err := mgr.CloneDatabaseStreaming(context.Background(), "app_db", "app_db_copy")
    if err == nil {
        t.Fatalf("CloneDatabaseStreaming seharusnya gagal saat mysqldump error")
    }

    logBytes, err := os.ReadFile(logPath)
    if err != nil {
        t.Fatalf("gagal membaca log: %v", err)
    }
    logText := string(logBytes)
    if !strings.Contains(logText, "CREATE DATABASE `app_db_copy` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;") {
        t.Fatalf("fallback charset/collation tidak diterapkan, log:\n%s", logText)
    }
    if !strings.Contains(logText, "DROP DATABASE IF EXISTS `app_db_copy`;") {
        t.Fatalf("rollback DROP DATABASE IF EXISTS tidak dijalankan saat mysqldump gagal, log:\n%s", logText)
    }
}

func TestCloneDatabaseStreamingRollbackOnMySQLFailure(t *testing.T) {
    mgr, _ := setupFakeCloneManager(t)

    logPath := filepath.Join(t.TempDir(), "clone.log")
    t.Setenv("HAVENAMP_MYSQL_CLONE_SCENARIO", "mysql_fail")
    t.Setenv("HAVENAMP_MYSQL_CLONE_LOG", logPath)

    err := mgr.CloneDatabaseStreaming(context.Background(), "app_db", "app_db_copy")
    if err == nil || !strings.Contains(err.Error(), "simulated import failure") {
        t.Fatalf("CloneDatabaseStreaming seharusnya gagal dengan stderr mysql, dapat: %v", err)
    }

    logBytes, err := os.ReadFile(logPath)
    if err != nil {
        t.Fatalf("gagal membaca log: %v", err)
    }
    if !strings.Contains(string(logBytes), "DROP DATABASE IF EXISTS `app_db_copy`;") {
        t.Fatalf("rollback DROP DATABASE IF EXISTS tidak dijalankan saat mysql gagal, log:\n%s", string(logBytes))
    }
}

func TestMySQLBaseClientArgsNoPasswordFlag(t *testing.T) {
    secret := "SuperSecret!Pass#123"
    tmpDir := filepath.Join(t.TempDir(), "tmp")
    mgr := NewMySQLManager(MySQLManagerConfig{
        MySQLBinDir: t.TempDir(),
        TempDir:     tmpDir,
        Host:        "127.0.0.1",
        Port:        3307,
        User:        "admin",
        Password:    secret,
    })

    baseArgs := mgr.baseClientArgs()
    for _, arg := range baseArgs {
        if strings.HasPrefix(arg, "-p") || strings.HasPrefix(arg, "--password") || strings.Contains(arg, secret) {
            t.Fatalf("baseClientArgs must never expose password flag or secret, got: %v", baseArgs)
        }
    }

    cnfPath, cleanup, err := mgr.writeTempDefaultsFile()
    if err != nil {
        t.Fatalf("writeTempDefaultsFile failed: %v", err)
    }
    if !strings.HasPrefix(strings.ToLower(filepath.Clean(cnfPath)), strings.ToLower(filepath.Clean(tmpDir))+string(os.PathSeparator)) {
        cleanup()
        t.Fatalf("defaults-extra-file %q should live inside TempDir %q", cnfPath, tmpDir)
    }
    rawCnf, err := os.ReadFile(cnfPath)
    if err != nil {
        cleanup()
        t.Fatalf("ReadFile defaults-extra-file: %v", err)
    }
    cnfText := string(rawCnf)
    if !strings.Contains(cnfText, "[client]") || !strings.Contains(cnfText, `password="`+secret+`"`) {
        cleanup()
        t.Fatalf("unexpected defaults-extra-file content: %q", cnfText)
    }

    fullArgs := mgr.clientArgs(cnfPath, "-e", "SELECT 1;")
    if len(fullArgs) == 0 || fullArgs[0] != "--defaults-extra-file="+cnfPath {
        cleanup()
        t.Fatalf("clientArgs must place --defaults-extra-file first, got: %v", fullArgs)
    }
    for _, arg := range fullArgs {
        if strings.HasPrefix(arg, "-p") || strings.HasPrefix(arg, "--password") || strings.Contains(arg, secret) {
            cleanup()
            t.Fatalf("clientArgs must never expose password flag or secret, got: %v", fullArgs)
        }
    }

    cleanup()
    if _, err := os.Stat(cnfPath); !os.IsNotExist(err) {
        t.Fatalf("cleanup must remove temp defaults-extra-file %s (err=%v)", cnfPath, err)
    }

    for _, bad := range []string{"bad\npass", "bad\rpass", "bad\x00pass"} {
        badMgr := NewMySQLManager(MySQLManagerConfig{TempDir: tmpDir, Password: bad})
        if _, _, err := badMgr.writeTempDefaultsFile(); err == nil {
            t.Fatalf("writeTempDefaultsFile must reject control char password %q", bad)
        }
    }
}

func TestCloneDatabaseStreamingUsesHexBlobAndBoundedStderr(t *testing.T) {
    t.Run("passes --hex-blob and streams binary hex payload under Job Object", func(t *testing.T) {
        mgr, _ := setupFakeCloneManager(t)

        logPath := filepath.Join(t.TempDir(), "clone-hex.log")
        stdinOut := filepath.Join(t.TempDir(), "streamed-hex.payload")
        t.Setenv("HAVENAMP_MYSQL_CLONE_SCENARIO", "success")
        t.Setenv("HAVENAMP_MYSQL_CLONE_LOG", logPath)
        t.Setenv("HAVENAMP_MYSQL_CLONE_STDIN_OUT", stdinOut)

        if err := mgr.CloneDatabaseStreaming(context.Background(), "app_db", "app_db_copy"); err != nil {
            t.Fatalf("CloneDatabaseStreaming failed: %v", err)
        }

        logBytes, err := os.ReadFile(logPath)
        if err != nil {
            t.Fatalf("ReadFile log: %v", err)
        }
        if !strings.Contains(string(logBytes), "--hex-blob") {
            t.Fatalf("mysqldump args missing --hex-blob, log:\n%s", string(logBytes))
        }

        streamed, err := os.ReadFile(stdinOut)
        if err != nil {
            t.Fatalf("ReadFile stdinOut: %v", err)
        }
        if !strings.Contains(string(streamed), "0xDEADBEEF") {
            t.Fatalf("expected hex-encoded binary payload in stream, got: %q", string(streamed))
        }
    })

    t.Run("caps stderr capture at maxCapturedStderrBytes under flood", func(t *testing.T) {
        mgr, _ := setupFakeCloneManager(t)
        t.Setenv("HAVENAMP_MYSQL_CLONE_SCENARIO", "stderr_flood")

        err := mgr.CloneDatabaseStreaming(context.Background(), "app_db", "app_db_copy")
        if err == nil {
            t.Fatal("expected error during stderr_flood scenario")
        }
        if len(err.Error()) > maxCapturedStderrBytes+512 {
            t.Fatalf("stderr error message exceeded bounded cap: len=%d cap=%d", len(err.Error()), maxCapturedStderrBytes)
        }

        // Also verify limitedBuffer directly caps writes cleanly.
        lb := &limitedBuffer{max: maxCapturedStderrBytes}
        payload := make([]byte, maxCapturedStderrBytes*3)
        for i := range payload {
            payload[i] = 'X'
        }
        n, wErr := lb.Write(payload)
        if wErr != nil || n != len(payload) {
            t.Fatalf("limitedBuffer.Write = (%d, %v), want (%d, nil)", n, wErr, len(payload))
        }
        if len(lb.String()) != maxCapturedStderrBytes {
            t.Fatalf("limitedBuffer retained %d bytes, want %d", len(lb.String()), maxCapturedStderrBytes)
        }
    })
}