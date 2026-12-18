package diagnostics

import (
	"reflect"
	"testing"
)

func TestParseNetshExcludedPortRangesLocaleIndependent(t *testing.T) {
	t.Parallel()

	englishOutput := `
Protocol tcp Port Exclusion Ranges

Start Port    End Port
----------    --------
        80          80
      5357        5357
     50000       50059     *

* - Administered port exclusions.
`

	nonEnglishOutput := `
Protokoll "tcp" - Portauschlussbereiche

Startport     Endport
----------    --------
       443         443
      8080        8080     *
     49152       49200

* - Verwaltete Portausschlüsse.
`

	japaneseOutput := `
プロトコル tcp ポート除外範囲

開始ポート    終了ポート
----------    --------
      3306        3306
     51000       51099     *
`

	tests := []struct {
		name   string
		output string
		want   []PortRange
	}{
		{
			name:   "English netsh output",
			output: englishOutput,
			want: []PortRange{
				{Start: 80, End: 80},
				{Start: 5357, End: 5357},
				{Start: 50000, End: 50059},
			},
		},
		{
			name:   "German non-English netsh output",
			output: nonEnglishOutput,
			want: []PortRange{
				{Start: 443, End: 443},
				{Start: 8080, End: 8080},
				{Start: 49152, End: 49200},
			},
		},
		{
			name:   "Japanese non-English netsh output",
			output: japaneseOutput,
			want: []PortRange{
				{Start: 3306, End: 3306},
				{Start: 51000, End: 51099},
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ParseNetshExcludedPortRanges(tc.output)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseNetshExcludedPortRanges() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEvaluatePortConflicts(t *testing.T) {
	t.Parallel()

	defaultPorts := ServicePorts{
		HTTP:           80,
		HTTPS:          443,
		MySQL:          3306,
		PHPWorkerPorts: []int{9001, 9002},
	}

	tests := []struct {
		name          string
		in            PortCheckInput
		canBind       func(int) bool
		wantStatus    Status
		wantHeal      bool
		wantSuggested int
		wantPlanHTTP  int
	}{
		{
			name: "port dipakai oleh PID HavenAMP sendiri tetap healthy",
			in: PortCheckInput{
				Ports:     defaultPorts,
				OwnedPIDs: map[int]bool{1234: true, 1235: true},
				Listeners: map[int]TCPListenerInfo{
					80:   {Port: 80, PID: 1234, ProcessName: "nginx.exe"},
					443:  {Port: 443, PID: 1234, ProcessName: "nginx.exe"},
					3306: {Port: 3306, PID: 1235, ProcessName: "mysqld.exe"},
				},
			},
			wantStatus:   StatusHealthy,
			wantHeal:     false,
			wantPlanHTTP: 80,
		},
		{
			name: "port dipakai executable di dalam folder runtime tetap healthy",
			in: PortCheckInput{
				Ports:       defaultPorts,
				RuntimeRoot: `C:\HavenAMP\runtime`,
				Listeners: map[int]TCPListenerInfo{
					80: {Port: 80, PID: 4444, ProcessName: "nginx.exe", ExePath: `C:\HavenAMP\runtime\bin\nginx\nginx.exe`},
				},
			},
			wantStatus:   StatusHealthy,
			wantHeal:     false,
			wantPlanHTTP: 80,
		},
		{
			name: "bentrok PID 4 System memicu critical dan sarankan 8080",
			in: PortCheckInput{
				Ports: defaultPorts,
				Listeners: map[int]TCPListenerInfo{
					80: {Port: 80, PID: 4, ProcessName: "System"},
				},
			},
			wantStatus:    StatusCritical,
			wantHeal:      true,
			wantSuggested: 8080,
			wantPlanHTTP:  8080,
		},
		{
			name: "rentang Hyper-V/WSL memblokir 80 dan 8080 sehingga pilih 8081",
			in: PortCheckInput{
				Ports: defaultPorts,
				ExcludedRanges: []PortRange{
					{Start: 75, End: 85},
					{Start: 8080, End: 8080},
				},
			},
			wantStatus:    StatusCritical,
			wantHeal:      true,
			wantSuggested: 8081,
			wantPlanHTTP:  8081,
		},
		{
			name: "kandidat pertama 8080 sibuk saat uji bind sehingga pilih 8081",
			in: PortCheckInput{
				Ports: defaultPorts,
				Listeners: map[int]TCPListenerInfo{
					80: {Port: 80, PID: 777, ProcessName: "httpd.exe"},
				},
			},
			canBind: func(port int) bool {
				return port != 8080
			},
			wantStatus:    StatusCritical,
			wantHeal:      true,
			wantSuggested: 8081,
			wantPlanHTTP:  8081,
		},
		{
			name: "kandidat 8080 dan 8081 sibuk sehingga pilih 8888",
			in: PortCheckInput{
				Ports: defaultPorts,
				Listeners: map[int]TCPListenerInfo{
					80:   {Port: 80, PID: 777, ProcessName: "httpd.exe"},
					8080: {Port: 8080, PID: 888, ProcessName: "caddy.exe"},
				},
			},
			canBind: func(port int) bool {
				return port != 8081
			},
			wantStatus:    StatusCritical,
			wantHeal:      true,
			wantSuggested: 8888,
			wantPlanHTTP:  8888,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eval := EvaluatePortConflicts(tc.in, tc.canBind)
			if eval.Item.ID != CheckIDPortConflicts {
				t.Errorf("ID = %q, want %q", eval.Item.ID, CheckIDPortConflicts)
			}
			if eval.Item.RequiresAdmin {
				t.Errorf("RequiresAdmin = true, want false")
			}
			if eval.Item.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q (summary=%q details=%v)", eval.Item.Status, tc.wantStatus, eval.Item.Summary, eval.Item.Details)
			}
			if eval.Item.CanSelfHeal != tc.wantHeal {
				t.Errorf("CanSelfHeal = %v, want %v", eval.Item.CanSelfHeal, tc.wantHeal)
			}
			if eval.Item.SuggestedPort != tc.wantSuggested {
				t.Errorf("SuggestedPort = %d, want %d", eval.Item.SuggestedPort, tc.wantSuggested)
			}
			if eval.Plan.HTTP != tc.wantPlanHTTP {
				t.Errorf("Plan.HTTP = %d, want %d", eval.Plan.HTTP, tc.wantPlanHTTP)
			}
			if eval.Item.Details == nil {
				t.Errorf("Details must never be nil")
			}
		})
	}
}

func TestIsProtectedSystemProcess(t *testing.T) {
	t.Parallel()

	const selfPID = 4242
	tests := []struct {
		name        string
		pid         int
		processName string
		want        bool
	}{
		{name: "negative PID", pid: -1, processName: "node.exe", want: true},
		{name: "PID 0 Idle", pid: 0, processName: "Idle", want: true},
		{name: "PID 4 System", pid: 4, processName: "System", want: true},
		{name: "self PID", pid: selfPID, processName: "custom.exe", want: true},
		{name: "System", pid: 100, processName: "System", want: true},
		{name: "Idle", pid: 101, processName: "Idle", want: true},
		{name: "Registry", pid: 102, processName: "Registry", want: true},
		{name: "smss.exe", pid: 103, processName: "smss.exe", want: true},
		{name: "csrss.exe", pid: 104, processName: "csrss.exe", want: true},
		{name: "wininit.exe", pid: 105, processName: "wininit.exe", want: true},
		{name: "services.exe", pid: 106, processName: "services.exe", want: true},
		{name: "lsass.exe uppercase", pid: 107, processName: "LSASS.EXE", want: true},
		{name: "lsaiso.exe", pid: 108, processName: "lsaiso.exe", want: true},
		{name: "winlogon.exe", pid: 109, processName: "winlogon.exe", want: true},
		{name: "fontdrvhost.exe", pid: 110, processName: "fontdrvhost.exe", want: true},
		{name: "dwm.exe", pid: 111, processName: "dwm.exe", want: true},
		{name: "svchost.exe mixed case", pid: 112, processName: "SvcHost.exe", want: true},
		{name: "explorer.exe", pid: 113, processName: "explorer.exe", want: true},
		{name: "taskmgr.exe", pid: 114, processName: "TaskMgr.exe", want: true},
		{name: "havenamp.exe", pid: 115, processName: "HavenAMP.exe", want: true},
		{name: "node.exe allowed", pid: 2100, processName: "node.exe", want: false},
		{name: "php-cgi.exe allowed", pid: 2101, processName: "php-cgi.exe", want: false},
		{name: "httpd.exe allowed", pid: 2102, processName: "httpd.exe", want: false},
		{name: "mysqld.exe allowed", pid: 2103, processName: "mysqld.exe", want: false},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsProtectedSystemProcess(tc.pid, tc.processName, selfPID); got != tc.want {
				t.Errorf("IsProtectedSystemProcess(%d, %q, %d) = %v, want %v", tc.pid, tc.processName, selfPID, got, tc.want)
			}
		})
	}
}

func TestEvaluatePortConflictsMetadata(t *testing.T) {
	t.Parallel()

	eval := EvaluatePortConflicts(PortCheckInput{
		Ports: ServicePorts{HTTP: 80, HTTPS: 443, MySQL: 3306},
		Listeners: map[int]TCPListenerInfo{
			80:   {Port: 80, PID: 1480, ProcessName: "svchost.exe", ExePath: `C:\Windows\System32\svchost.exe`},
			3306: {Port: 3306, PID: 9120, ProcessName: "httpd.exe", ExePath: `C:\xampp\apache\bin\httpd.exe`},
		},
		SelfPID: 7777,
	}, nil)

	if len(eval.Item.Conflicts) != 2 {
		t.Fatalf("len(Conflicts) = %d, want 2: %+v", len(eval.Item.Conflicts), eval.Item.Conflicts)
	}

	httpC := eval.Item.Conflicts[0]
	if httpC.Port != 80 || httpC.PID != 1480 || httpC.ProcessName != "svchost.exe" || httpC.CanTerminate || httpC.BlockedReason == "" {
		t.Errorf("unexpected protected conflict metadata: %+v", httpC)
	}

	mysqlC := eval.Item.Conflicts[1]
	if mysqlC.Port != 3306 || mysqlC.PID != 9120 || mysqlC.ProcessName != "httpd.exe" || !mysqlC.CanTerminate || mysqlC.BlockedReason != "" || mysqlC.ExecutablePath != `C:\xampp\apache\bin\httpd.exe` {
		t.Errorf("unexpected terminable conflict metadata: %+v", mysqlC)
	}
}
