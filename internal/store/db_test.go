package store

import (
	"testing"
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
