package diskusage

import "testing"

func TestDiskUsageQuotaLimited(t *testing.T) {
	du := &DiskUsage{
		freeBytes:  900 * 1024,
		totalBytes: 100 * 1024,
		availBytes: 25 * 1024,
	}
	if got := du.Available(); got != 25*1024 {
		t.Fatalf("Available() = %d, want %d", got, 25*1024)
	}
	if got := du.Used(); got != 75*1024 {
		t.Fatalf("Used() = %d, want %d", got, 75*1024)
	}
	if got := du.Usage(); got != 0.75 {
		t.Fatalf("Usage() = %v, want 0.75", got)
	}
}
