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
