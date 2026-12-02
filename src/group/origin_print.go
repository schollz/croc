package group

// origin_print.go: mọi thứ origin in ra màn hình.

import (
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/schollz/croc/v11/src/models"
)

func (o *Origin) printf(format string, args ...any) {
	fmt.Fprintf(o.out, "%s  %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// sourceName: tên hiển thị của một nguồn: "origin" hoặc "#2 may-2".
func (o *Origin) sourceName(id int) string {
	if id == originID {
		return "origin"
	}
	if m := o.members[id]; m != nil {
		return fmt.Sprintf("#%d %s", m.id, m.name)
	}
	return fmt.Sprintf("#%d", id)
}

func (o *Origin) printHeader() {
	exe := o.cfg.ExeName
	if exe == "" {
		exe = "croc"
	}
	mode := o.cfg.Mode
	if mode == modeP2P {
		mode = fmt.Sprintf("p2p (mỗi nguồn gửi tối đa %d lượt cùng lúc)", o.cfg.Slots)
	}
	fmt.Fprintf(o.out, "\ncroc group: người gửi gốc (origin)\n")
	fmt.Fprintf(o.out, "  File:    %s (%.1f MiB)\n", o.fileName, float64(o.size)/(1<<20))
	fmt.Fprintf(o.out, "  SHA-256: %s\n", o.sha)
	fmt.Fprintf(o.out, "  Chế độ:  %s\n", mode)
	if o.cfg.ThrottleUpload != "" {
		fmt.Fprintf(o.out, "  Giới hạn gửi: %s/s cho mỗi máy (dùng chung cho mọi lượt gửi của máy đó)\n", o.cfg.ThrottleUpload)
	}
	fmt.Fprintf(o.out, "  Relay:   %s\n\n", o.cfg.RelayAddress)
	fmt.Fprintf(o.out, "Mã nhóm:  %s\n\n", o.code)
	fmt.Fprintf(o.out, "Trên mỗi máy thành viên, chạy trong PowerShell:\n")
	if o.cfg.RelayAddress != models.DEFAULT_RELAY {
		fmt.Fprintf(o.out, "  $env:CROC_RELAY = \"%s\"\n", o.cfg.RelayAddress)
	}
	fmt.Fprintf(o.out, "  $env:CROC_SECRET = \"%s\"\n", o.code)
	fmt.Fprintf(o.out, "  .\\%s group join\n", exe)
	if o.cfg.RelayPassword != models.DEFAULT_PASSPHRASE {
		fmt.Fprintf(o.out, "  (Relay có mật khẩu riêng: mỗi máy đặt thêm $env:CROC_PASS. Mật khẩu không được in ra đây.)\n")
	}
	fmt.Fprintln(o.out)
	if o.cfg.Expect > 0 {
		fmt.Fprintf(o.out, "Đang chờ thành viên: đủ %d người sẽ tự bắt đầu; nhấn Enter để bắt đầu sớm.\n\n", o.cfg.Expect)
	} else {
		fmt.Fprintf(o.out, "Đang chờ thành viên: nhấn Enter để bắt đầu gửi.\n\n")
	}
}

func (o *Origin) printSummary(r *OriginResult) {
	fmt.Fprintf(o.out, "\n=== Hoàn tất sau %.1f s (chế độ %s) ===\n", r.Total.Seconds(), o.cfg.Mode)
	members := append([]MemberSummary(nil), r.Members...)
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
	w := tabwriter.NewWriter(o.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "#\tThành viên\tKết quả\tXong lúc (s)\tNhận từ\tĐường\tSố lần thử\tĐã gửi tiếp")
	var banned []string
	for _, m := range members {
		elapsed, from, route := "-", "-", "-"
		if m.Status == statusDone {
			elapsed = fmt.Sprintf("%.1f", m.Elapsed.Seconds())
			from, route = m.From, m.Route
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%d\t%d\n", m.ID, m.Name, m.Status, elapsed, from, route, m.Attempts, m.Sent)
		if m.Banned {
			banned = append(banned, fmt.Sprintf("#%d %s", m.ID, m.Name))
		}
	}
	w.Flush()
	sizeMiB := float64(o.size) / (1 << 20)
	fmt.Fprintf(o.out, "Origin đã gửi %d lượt (%.1f MiB), các thành viên gửi tiếp %d lượt (%.1f MiB). Origin gửi cùng lúc nhiều nhất %d lượt.\n",
		r.OriginSent, float64(r.OriginSent)*sizeMiB, r.MemberSent, float64(r.MemberSent)*sizeMiB, r.MaxConcurrent)
	if len(banned) > 0 {
		fmt.Fprintf(o.out, "Nguồn bị cấm vì gửi file sai: %s\n", strings.Join(banned, ", "))
	}
}
