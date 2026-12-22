package cmd

import (
	"image"
	"os"
	"strings"
	"testing"

	"github.com/prem0x01/ncCmdExe/internal/core"
)

// resetFlags restores every mode-selecting package var to its zero value
// after a test, since computeNoAction/resolveTarget read the shared
// package-level flag variables set up by cobra in init().
func resetFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		listen = false
		scan = false
		execute = ""
		shell = false
		streaming = false
		execMode = false
		ttyMode = false
		uploadFile = ""
		recvFile = false
		useTLS = false
		pskFlag = ""
		pinFlag = ""
		certFile = ""
		retries = 0
		zeroIO = false
	})
}

func TestComputeNoActionAllFlagsSelectAnAction(t *testing.T) {
	// One test case per mode flag: setting it alone must make computeNoAction
	// report false. This is a regression test for the bug where --tty was
	// left out of the noAction check and silently fell through to the TUI.
	cases := []struct {
		name string
		set  func()
	}{
		{"listen", func() { listen = true }},
		{"scan", func() { scan = true }},
		{"execute", func() { execute = "whoami" }},
		{"shell", func() { shell = true }},
		{"streaming", func() { streaming = true }},
		{"execMode", func() { execMode = true }},
		{"ttyMode", func() { ttyMode = true }},
		{"tls", func() { useTLS = true }},
		{"retry", func() { retries = 2 }},
		{"zeroIO", func() { zeroIO = true }},
		{"psk", func() { pskFlag = "x" }},
		{"pin", func() { pinFlag = "ab" }},
		{"uploadFile", func() { uploadFile = "file.txt" }},
		{"recvFile", func() { recvFile = true }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetFlags(t)
			tc.set()
			if computeNoAction() {
				t.Errorf("computeNoAction() = true after setting %s; want false", tc.name)
			}
		})
	}
}

func TestComputeNoActionTrueWhenNothingSet(t *testing.T) {
	resetFlags(t)
	if !computeNoAction() {
		t.Error("computeNoAction() = false with no mode flags set; want true")
	}
}

func TestResolveTarget(t *testing.T) {
	cases := []struct {
		name string
		host string
		args []string
		want string
	}{
		{"positional arg wins", "fallback.example", []string{"10.0.0.5"}, "10.0.0.5"},
		{"falls back to --host flag", "fallback.example", nil, "fallback.example"},
		{"empty when neither set", "", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTarget(tc.host, tc.args)
			if got != tc.want {
				t.Errorf("resolveTarget(%q, %v) = %q, want %q", tc.host, tc.args, got, tc.want)
			}
		})
	}
}

func TestParseRegionValid(t *testing.T) {
	cases := []struct {
		in   string
		want image.Rectangle
	}{
		{"0,0,1280x720", image.Rect(0, 0, 1280, 720)},
		{"100,50,640x480", image.Rect(100, 50, 740, 530)},
		// Non-primary monitors can have a negative origin in the virtual
		// desktop's coordinate space (see screenshot.GetDisplayBounds).
		{"-1920,0,1920x1080", image.Rect(-1920, 0, 0, 1080)},
		{" 0 , 0 , 100x100 ", image.Rect(0, 0, 100, 100)},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := parseRegion(tc.in)
			if err != nil {
				t.Fatalf("parseRegion(%q): unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("parseRegion(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseRegionInvalid(t *testing.T) {
	cases := []string{
		"",
		"0,0",
		"0,0,0",
		"a,0,100x100",
		"0,a,100x100",
		"0,0,axb",
		"0,0,100",
		"0,0,0x100",
		"0,0,100x0",
		"0,0,-100x100",
		"0,0,60000x60000",        // exceeds stream.MaxRegionDim
		"0,0,100x60000",          // height alone exceeds the max
		"99999999999,0,100x100",  // origin exceeds maxRegionCoord
		"0,-99999999999,100x100", // negative origin exceeds maxRegionCoord
	}
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			if _, err := parseRegion(in); err == nil {
				t.Errorf("parseRegion(%q): expected error, got nil", in)
			}
		})
	}
}

func TestParseRegionAllowsExactlyMaxDim(t *testing.T) {
	got, err := parseRegion("0,0,16384x16384")
	if err != nil {
		t.Fatalf("parseRegion at exactly MaxRegionDim: unexpected error: %v", err)
	}
	want := image.Rect(0, 0, 16384, 16384)
	if got != want {
		t.Errorf("parseRegion(0,0,16384x16384) = %v, want %v", got, want)
	}
}

func TestPrepareStreamOptionsValid(t *testing.T) {
	opts, err := prepareStreamOptions(1, "", 50, 3)
	if err != nil {
		t.Fatalf("prepareStreamOptions: %v", err)
	}
	if opts.Display != 1 || opts.Scale != 50 {
		t.Errorf("opts = %+v, want Display=1 Scale=50", opts)
	}
}

func TestPrepareStreamOptionsRejectsScaleOutOfRange(t *testing.T) {
	for _, scale := range []int{-1, 101, 1000} {
		if _, err := prepareStreamOptions(0, "", scale, 3); err == nil {
			t.Errorf("prepareStreamOptions(scale=%d): expected error, got nil", scale)
		}
	}
}

func TestPrepareStreamOptionsRejectsOutOfRangeDisplay(t *testing.T) {
	// This is the regression case: a bad --display used to pass every
	// pre-Start() check and only surface once a client connected, hanging
	// in a silent retry loop instead of erroring at startup.
	if _, err := prepareStreamOptions(5, "", 0, 3); err == nil {
		t.Error("prepareStreamOptions(display=5, activeDisplays=3): expected error, got nil")
	}
}

func TestPrepareStreamOptionsRegionSkipsDisplayValidation(t *testing.T) {
	// --region overrides --display entirely, so an out-of-range --display
	// alongside a valid --region must not be rejected.
	opts, err := prepareStreamOptions(99, "0,0,100x100", 0, 1)
	if err != nil {
		t.Fatalf("prepareStreamOptions with region set: unexpected error: %v", err)
	}
	if opts.Region == nil {
		t.Fatal("opts.Region = nil, want a parsed rectangle")
	}
}

func TestPrepareStreamOptionsInvalidRegionPropagates(t *testing.T) {
	if _, err := prepareStreamOptions(0, "garbage", 0, 3); err == nil {
		t.Error("prepareStreamOptions with invalid region: expected error, got nil")
	}
}

func TestResolveCaptureOptionsNoRegion(t *testing.T) {
	opts, err := resolveCaptureOptions(2, "", 50)
	if err != nil {
		t.Fatalf("resolveCaptureOptions: %v", err)
	}
	if opts.Display != 2 || opts.Scale != 50 || opts.Region != nil {
		t.Errorf("opts = %+v, want Display=2 Scale=50 Region=nil", opts)
	}
}

func TestResolveCaptureOptionsWithRegion(t *testing.T) {
	opts, err := resolveCaptureOptions(0, "0,0,800x600", 0)
	if err != nil {
		t.Fatalf("resolveCaptureOptions: %v", err)
	}
	if opts.Region == nil {
		t.Fatal("opts.Region = nil, want a parsed rectangle")
	}
	want := image.Rect(0, 0, 800, 600)
	if *opts.Region != want {
		t.Errorf("opts.Region = %v, want %v", *opts.Region, want)
	}
}

func TestResolveCaptureOptionsInvalidRegion(t *testing.T) {
	if _, err := resolveCaptureOptions(0, "not-a-region", 0); err == nil {
		t.Error("expected error for invalid region, got nil")
	}
}

func TestSelectMode(t *testing.T) {
	cases := []struct {
		name    string
		set     func()
		want    core.Mode
		wantErr string
	}{
		{"none", func() {}, core.ModeRelay, ""},
		{"execute", func() { execute = "id" }, core.ModeExecute, ""},
		{"shell", func() { shell = true }, core.ModeShell, ""},
		{"exec-mode", func() { execMode = true }, core.ModeExecREPL, ""},
		{"tty", func() { ttyMode = true }, core.ModeTTY, ""},
		{"stream", func() { streaming = true }, core.ModeStream, ""},
		{"tty+stream", func() { ttyMode = true; streaming = true }, core.ModeRelay, "--tty, --stream"},
		{"execute+shell", func() { execute = "id"; shell = true }, core.ModeRelay, "--execute, --shell"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetFlags(t)
			tc.set()
			got, err := selectMode()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got (%v, %v), want %v", got, err, tc.want)
			}
		})
	}
}

func TestParseSize(t *testing.T) {
	ok := map[string]uint64{"0": 0, "123": 123, "1K": 1024, "500m": 500 << 20, "2G": 2 << 30, "1GB": 1 << 30, " 3T ": 3 << 40}
	for in, want := range ok {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "-1", "1.5G", "G", "99999999999T"} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) succeeded, want error", in)
		}
	}
}

func TestValidateTransferFlags(t *testing.T) {
	cases := []struct {
		name      string
		upload    string
		recv      bool
		mode      core.Mode
		listening bool
		wantErr   string
	}{
		{"none", "", false, core.ModeRelay, false, ""},
		{"upload with exec-mode", "f", false, core.ModeExecREPL, false, ""},
		{"upload without exec-mode", "f", false, core.ModeRelay, false, "requires --exec-mode"},
		{"upload on a server", "f", false, core.ModeExecREPL, true, "client option"},
		{"recv is dead", "", true, core.ModeExecREPL, false, "!download"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetFlags(t)
			uploadFile, recvFile = tc.upload, tc.recv
			err := validateTransferFlags(tc.mode, tc.listening)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

// ── securityFromFlags ─────────────────────────────────────────────────────────

func TestSecurityFromFlagsOK(t *testing.T) {
	// Directly set the package-level flag vars that securityFromFlags reads.
	origTLS, origCert, origKey, origPSK, origPin, origBind := useTLS, certFile, keyFile, pskFlag, pinFlag, bindAddr
	t.Cleanup(func() {
		useTLS, certFile, keyFile, pskFlag, pinFlag, bindAddr = origTLS, origCert, origKey, origPSK, origPin, origBind
	})

	useTLS = true
	certFile = ""
	keyFile = ""
	pskFlag = "s3cret"
	pinFlag = ""
	bindAddr = "127.0.0.1"

	sec, err := securityFromFlags()
	if err != nil {
		t.Fatalf("securityFromFlags: %v", err)
	}
	if !sec.TLS || sec.PSK != "s3cret" || sec.Bind != "127.0.0.1" {
		t.Errorf("unexpected Security: %+v", sec)
	}
}

func TestSecurityFromFlagsCertWithoutKeyRejected(t *testing.T) {
	origCert, origKey := certFile, keyFile
	t.Cleanup(func() { certFile, keyFile = origCert, origKey })

	certFile = "/tmp/fake.pem"
	keyFile = ""

	_, err := securityFromFlags()
	if err == nil {
		t.Error("expected error when --cert given without --key")
	}
}

func TestSecurityFromFlagsPinWithoutTLSRejected(t *testing.T) {
	origTLS, origPin, origCert, origKey := useTLS, pinFlag, certFile, keyFile
	t.Cleanup(func() { useTLS, pinFlag, certFile, keyFile = origTLS, origPin, origCert, origKey })

	useTLS = false
	certFile = ""
	keyFile = ""
	pinFlag = "aabbcc"

	_, err := securityFromFlags()
	if err == nil {
		t.Error("expected error when --pin given without --tls")
	}
}

func TestSecurityFromFlagsPSKFromEnv(t *testing.T) {
	origPSK := pskFlag
	t.Cleanup(func() { pskFlag = origPSK; os.Unsetenv("NCCMDEXE_PSK") })

	pskFlag = ""
	os.Setenv("NCCMDEXE_PSK", "env-psk-value")

	sec, err := securityFromFlags()
	if err != nil {
		t.Fatalf("securityFromFlags: %v", err)
	}
	if sec.PSK != "env-psk-value" {
		t.Errorf("PSK = %q, want env-psk-value", sec.PSK)
	}
}

func TestStreamRate(t *testing.T) {
	for _, tc := range []struct {
		fps, quality int
		ok           bool
	}{{15, 60, true}, {1, 1, true}, {60, 100, true}, {0, 60, false}, {61, 60, false}, {15, 0, false}, {15, 101, false}} {
		if err := streamRate(tc.fps, tc.quality); (err == nil) != tc.ok {
			t.Errorf("streamRate(%d, %d) = %v, want ok=%v", tc.fps, tc.quality, err, tc.ok)
		}
	}
}
