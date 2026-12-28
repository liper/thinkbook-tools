//go:build windows

package hw

import "testing"

func TestNormalizeHPDField(t *testing.T) {
	cases := []struct {
		field   string
		val     uint32
		want    string
		wantErr bool
	}{
		{"approach", 1, "Approach", false},
		{"Approach", 0, "Approach", false},
		{"Approach", 2, "", true},
		{"ApproachDistance", 2, "ApproachDistance", false},
		{"ApproachDistance", 0, "", true},
		{"ApproachDistance", 4, "", true},
		{"present_leave", 1, "PresentLeave", false},
		{"LeaveWait", 3, "LeaveWait", false},
		{"LeaveWait", 0, "", true},
		{"LeaveDistance", 1, "LeaveDistance", false},
		{"video", 1, "Video", false},
		{"ACIdleTimeout", 1800, "ACIdleTimeout", false},
		{"ACIdleTimeout", 10, "", true},
		{"DCVideoTimeout", 180, "DCVideoTimeout", false},
		{"UnknownKey", 1, "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeHPDField(tc.field, tc.val)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeHPDField(%q, %d) expected error, got %q", tc.field, tc.val, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("NormalizeHPDField(%q, %d) = (%q, %v), want (%q, nil)", tc.field, tc.val, got, err, tc.want)
		}
	}
}

func TestNormalizeOSDField(t *testing.T) {
	reg, key, _, err := NormalizeOSDField("caps")
	if err != nil || reg != "ShowCapslkOSD" || key != "caps" {
		t.Fatalf("caps unexpected: reg=%q key=%q err=%v", reg, key, err)
	}
	reg, key, _, err = NormalizeOSDField("ShowNumlkOSD")
	if err != nil || reg != "ShowNumlkOSD" || key != "num" {
		t.Fatalf("num unexpected: reg=%q key=%q err=%v", reg, key, err)
	}
	if _, _, _, err := NormalizeOSDField("fnlock"); err == nil {
		t.Fatalf("expected invalid OSD field to fail")
	}
}
