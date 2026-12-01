package diskusage

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestNewDiskUsageMatchesGetDiskFreeSpaceEx(t *testing.T) {
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(windows.StringToUTF16Ptr("."), &avail, &total, &free); err != nil {
		t.Fatal(err)
	}
	usage := NewDiskUsage(".")
	if usage.Size() != total {
		t.Fatalf("Size() = %d, want %d", usage.Size(), total)
	}
	const slack = 64 << 20
	if d := int64(usage.Available()) - int64(avail); d > slack || d < -slack {
		t.Fatalf("Available() = %d, want about %d", usage.Available(), avail)
	}
	if d := int64(usage.Free()) - int64(free); d > slack || d < -slack {
		t.Fatalf("Free() = %d, want about %d", usage.Free(), free)
	}
}
