package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/enrollment"
)

func TestFullSecurityContractSetupAuthCSRFSessionExpiryConflictAndSelfIsolation(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	hub := enrollment.NewHub(5 * time.Minute)
	chg := changes.NewManager(60 * time.Second)
	s := New(hub, chg)
	s.SetClock(func() time.Time { return now })

	admin := httptest.NewServer(s.Handler())
	defer admin.Close()
	cli := admin.Client()

	// 1. Unauthenticated access to /v1/status MUST return 401
	res, _ := cli.Get(admin.URL + "/v1/status")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /v1/status must be 401, got %d", res.StatusCode)
	}

	// 2. Bad Host/Origin check -> 403
	badReq, _ := http.NewRequest("GET", admin.URL+"/v1/status", nil)
	badReq.Header.Set("Origin", "https://evil.example")
	res, _ = cli.Do(badReq)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("bad Origin must be 403, got %d", res.StatusCode)
	}

	// 3. Setup with OTP works once, then closes permanently with 409
	otp := s.SetupOTP()
	res, _ = cli.Post(admin.URL+"/v1/setup", "application/json", strings.NewReader(`{"otp":"`+otp+`","password":"correct-horse-battery-99"}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("setup failed: %d", res.StatusCode)
	}
	res, _ = cli.Post(admin.URL+"/v1/setup", "application/json", strings.NewReader(`{"otp":"`+otp+`","password":"correct-horse-battery-99"}`))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("second setup must be 409, got %d", res.StatusCode)
	}

	// 4. Login -> cookie + CSRF token
	res, _ = cli.Post(admin.URL+"/v1/session", "application/json", strings.NewReader(`{"password":"correct-horse-battery-99"}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %d", res.StatusCode)
	}
	cookies := res.Cookies()
	var loginOut struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(res.Body).Decode(&loginOut)

	// 5. Mutating request WITHOUT CSRF token -> 403 (T08)
	reqNoCSRF, _ := http.NewRequest("POST", admin.URL+"/v1/changes/preview", strings.NewReader(`{"kind":"firewall","after":"v1"}`))
	for _, c := range cookies {
		reqNoCSRF.AddCookie(c)
	}
	res, _ = cli.Do(reqNoCSRF)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF must be 403, got %d", res.StatusCode)
	}

	// 6. Preview with CSRF succeeds, then simulate E08-04 idle session expiry -> apply returns 401
	reqPrev, _ := http.NewRequest("POST", admin.URL+"/v1/changes/preview", strings.NewReader(`{"kind":"firewall","after":"v1"}`))
	for _, c := range cookies {
		reqPrev.AddCookie(c)
	}
	reqPrev.Header.Set("X-CSRF-Token", loginOut.CSRFToken)
	res, _ = cli.Do(reqPrev)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("preview failed: %d", res.StatusCode)
	}
	var prevOut struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(res.Body).Decode(&prevOut)

	// Expire session (E08-04)
	now = now.Add(20 * time.Minute)
	reqApply, _ := http.NewRequest("POST", admin.URL+"/v1/changes/"+prevOut.ID+"/apply", nil)
	for _, c := range cookies {
		reqApply.AddCookie(c)
	}
	reqApply.Header.Set("X-CSRF-Token", loginOut.CSRFToken)
	reqApply.Header.Set("If-Match", "0")
	res, _ = cli.Do(reqApply)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("E08-04 expired session must return 401 on apply, got %d", res.StatusCode)
	}

	// 7. E08-06 Separate self-health listener: peer authenticated ONLY by tunnel source IP
	dev, err := hub.Enroll("dev1", "Laptop", "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg=", "home")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Confirm("dev1", dev.Fingerprint); err != nil {
		t.Fatal(err)
	}
	selfH := s.SelfHealthHandler()

	// Spoofed header from wrong IP -> 403
	rrBad := httptest.NewRecorder()
	reqSpoof := httptest.NewRequest("GET", "/v1/self/health", nil)
	reqSpoof.RemoteAddr = "10.77.100.99:50000"
	reqSpoof.Header.Set("X-Peer-Id", "dev1")
	selfH.ServeHTTP(rrBad, reqSpoof)
	if rrBad.Code != http.StatusForbidden {
		t.Fatalf("E08-06 spoofed peer IP must be 403, got %d", rrBad.Code)
	}

	// Real tunnel IP (10.77.100.2) -> 200 with ONLY own device info
	rrOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest("GET", "/v1/self/health", nil)
	reqOK.RemoteAddr = "10.77.100.2:50000"
	selfH.ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusOK || !strings.Contains(rrOK.Body.String(), `"deviceId":"dev1"`) {
		t.Fatalf("expected 200 for active peer tunnel IP, got %d %s", rrOK.Code, rrOK.Body.String())
	}

	// Admin path on self listener MUST NOT exist (404)
	rrAdmin := httptest.NewRecorder()
	reqAdmin := httptest.NewRequest("GET", "/v1/devices", nil)
	reqAdmin.RemoteAddr = "10.77.100.2:50000"
	selfH.ServeHTTP(rrAdmin, reqAdmin)
	if rrAdmin.Code != http.StatusNotFound {
		t.Fatalf("E08-06 admin route exposed on self listener: %d", rrAdmin.Code)
	}
}
