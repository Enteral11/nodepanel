package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreLifecycle(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Admin auth & password validation
	if err := st.CreateAdmin("admin", "short"); err == nil {
		t.Fatal("expected error for <8 byte password")
	}
	if err := st.CreateAdmin("admin", "StrongPass123"); err != nil {
		t.Fatalf("CreateAdmin: %v", err)
	}
	if !st.VerifyAdmin("admin", "StrongPass123") {
		t.Fatal("expected valid password to verify")
	}
	if st.VerifyAdmin("admin", "WrongPass123") {
		t.Fatal("expected wrong password to fail")
	}

	// Client CRUD, rotation, traffic
	ok, err := st.AddClient("myphone")
	if err != nil || !ok {
		t.Fatalf("AddClient: ok=%v err=%v", ok, err)
	}
	dup, err := st.AddClient("myphone")
	if err != nil || dup {
		t.Fatalf("expected duplicate add to return false, got dup=%v err=%v", dup, err)
	}
	c, err := st.GetClient("myphone")
	if err != nil || c == nil || !c.Enabled {
		t.Fatalf("GetClient: %+v %v", c, err)
	}
	oldCred, newCred, err := st.RotateClientCredentials("myphone")
	if err != nil || oldCred.SubToken == newCred.SubToken || oldCred.UUID == newCred.UUID {
		t.Fatalf("RotateClientCredentials failed: %v", err)
	}
	if err := st.AddTraffic(map[string][2]int64{"myphone": {1024, 4096}}); err != nil {
		t.Fatalf("AddTraffic: %v", err)
	}
	tr := st.AllTraffic()["myphone"]
	if tr.Uplink != 1024 || tr.Downlink != 4096 || tr.LastSeen == "" {
		t.Fatalf("unexpected traffic: %+v", tr)
	}

	// Session epoch bump
	e0 := st.GetSessionEpoch()
	e1, err := st.BumpSessionEpoch()
	if err != nil || e1 != e0+1 {
		t.Fatalf("BumpSessionEpoch: %d -> %d (%v)", e0, e1, err)
	}
}

func TestQuotasExpiryDailyTrafficAndBackupRestore(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if err := st.CreateAdmin("admin", "StrongPass123"); err != nil {
		t.Fatalf("CreateAdmin: %v", err)
	}

	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	nextMonth := time.Now().AddDate(0, 1, 0).Format("2006-01-02")

	// Over-quota user, expired user, and healthy user
	if ok, err := st.AddClientWithLimits("over_quota", 1000, nextMonth); !ok || err != nil {
		t.Fatalf("AddClientWithLimits over_quota: %v %v", ok, err)
	}
	if ok, err := st.AddClientWithLimits("expired_u", 0, yesterday); !ok || err != nil {
		t.Fatalf("AddClientWithLimits expired_u: %v %v", ok, err)
	}
	if ok, err := st.AddClientWithLimits("healthy_u", 10_000, nextMonth); !ok || err != nil {
		t.Fatalf("AddClientWithLimits healthy_u: %v %v", ok, err)
	}

	if err := st.AddTraffic(map[string][2]int64{
		"over_quota": {400, 700}, // 1100 >= 1000
		"healthy_u":  {500, 500}, // 1000 < 10000
	}); err != nil {
		t.Fatalf("AddTraffic: %v", err)
	}

	paused, err := st.EnforceLimits()
	if err != nil {
		t.Fatalf("EnforceLimits: %v", err)
	}
	if len(paused) != 2 {
		t.Fatalf("expected 2 paused users, got %v", paused)
	}
	if c, _ := st.GetClient("over_quota"); c == nil || c.Enabled {
		t.Fatalf("expected over_quota to be paused: %+v", c)
	}
	if c, _ := st.GetClient("expired_u"); c == nil || c.Enabled {
		t.Fatalf("expected expired_u to be paused: %+v", c)
	}
	if c, _ := st.GetClient("healthy_u"); c == nil || !c.Enabled {
		t.Fatalf("expected healthy_u to remain enabled: %+v", c)
	}

	// 7-day daily traffic aggregation
	days := st.RecentDailyTraffic(7)
	if len(days) != 7 {
		t.Fatalf("expected 7 daily buckets, got %d", len(days))
	}
	today := days[len(days)-1]
	if today.Uplink != 900 || today.Downlink != 1200 {
		t.Fatalf("unexpected today daily traffic: %+v", today)
	}

	// Logs retrieval
	st.RecordLogin("admin", "192.0.2.10", true)
	st.LogAction("test op", "healthy_u", "ok", "detail")
	if ll := st.ListLoginLogs(5); len(ll) == 0 || ll[0].IP != "192.0.2.10" {
		t.Fatalf("unexpected login logs: %+v", ll)
	}
	if ol := st.ListOperationLogs(5); len(ol) == 0 {
		t.Fatalf("expected operation logs")
	}

	// Online WAL-safe backup + validation + restore round-trip
	bakFile := filepath.Join(t.TempDir(), "backup.db")
	if err := st.BackupTo(bakFile); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	if err := ValidateBackupFile(bakFile); err != nil {
		t.Fatalf("ValidateBackupFile: %v", err)
	}

	// Corrupt file must be rejected
	badFile := filepath.Join(t.TempDir(), "not-a-db.txt")
	_ = os.WriteFile(badFile, []byte("not sqlite"), 0o600)
	if err := st.RestoreFrom(badFile); err == nil {
		t.Fatal("expected RestoreFrom to reject invalid file")
	}

	// Delete healthy_u then restore from backup
	if err := st.DeleteClient("healthy_u"); err != nil {
		t.Fatalf("DeleteClient: %v", err)
	}
	if c, _ := st.GetClient("healthy_u"); c != nil {
		t.Fatal("healthy_u should be deleted before restore")
	}
	if err := st.RestoreFrom(bakFile); err != nil {
		t.Fatalf("RestoreFrom: %v", err)
	}
	if c, _ := st.GetClient("healthy_u"); c == nil || c.QuotaBytes != 10_000 {
		t.Fatalf("healthy_u should be restored with quota: %+v", c)
	}
}

func TestMonthlyResetTrafficClearAndQuota80Warning(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	nextYear := time.Now().AddDate(1, 0, 0).Format("2006-01-02")
	if ok, err := st.AddClientFull("monthly_u", 1000, nextYear, "老妈 iPhone", 5); !ok || err != nil {
		t.Fatalf("AddClientFull: %v %v", ok, err)
	}
	c, _ := st.GetClient("monthly_u")
	if c == nil || c.Note != "老妈 iPhone" || c.ResetDay != 5 {
		t.Fatalf("unexpected client metadata: %+v", c)
	}

	// Hit 85% -> CheckQuotaWarnings triggers once
	_ = st.AddTraffic(map[string][2]int64{"monthly_u": {350, 500}})
	warned, err := st.CheckQuotaWarnings()
	if err != nil || len(warned) != 1 || warned[0].Name != "monthly_u" {
		t.Fatalf("expected 1 quota warning, got %v (%v)", warned, err)
	}
	// Second check should not duplicate alert
	warned2, _ := st.CheckQuotaWarnings()
	if len(warned2) != 0 {
		t.Fatalf("expected duplicate warning suppressed, got %v", warned2)
	}

	// Exceed quota -> auto paused
	_ = st.AddTraffic(map[string][2]int64{"monthly_u": {0, 300}})
	paused, _ := st.EnforceLimits()
	if len(paused) != 1 {
		t.Fatalf("expected monthly_u auto paused, got %v", paused)
	}

	// Simulate next month day 5 -> ProcessMonthlyResetsAt resets traffic & re-enables!
	futureReset := time.Date(time.Now().Year(), time.Now().Month()+1, 5, 10, 0, 0, 0, time.Local)
	resets, err := st.ProcessMonthlyResetsAt(futureReset)
	if err != nil || len(resets) != 1 || resets[0] != "monthly_u" {
		t.Fatalf("expected monthly reset to run, got %v (%v)", resets, err)
	}
	c, _ = st.GetClient("monthly_u")
	tr := st.AllTraffic()["monthly_u"]
	if !c.Enabled || tr.Uplink != 0 || tr.Downlink != 0 || c.Warned80 {
		t.Fatalf("client not cleanly reset: client=%+v traffic=%+v", c, tr)
	}

	// Running again in same month must be a no-op
	resets2, _ := st.ProcessMonthlyResetsAt(futureReset.AddDate(0, 0, 2))
	if len(resets2) != 0 {
		t.Fatalf("expected monthly reset idempotent in same month, got %v", resets2)
	}
}
