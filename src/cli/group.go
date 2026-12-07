package cli

// Lệnh `croc group` (nhóm 3, NVL, môn Lập trình mạng): gửi MỘT file cho CẢ
// NHÓM. File này chỉ đọc cờ dòng lệnh rồi gọi package src/group, nơi có toàn
// bộ phần xử lý.

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/group"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/models"
)

func groupCommand() *cli.Command {
	return &cli.Command{
		Name:        "group",
		Usage:       "gửi một file cho cả nhóm (xem: croc group send -h, croc group join -h)",
		Description: "origin chạy `group send`, các thành viên chạy `group join` với mã nhóm trong CROC_SECRET",
		Subcommands: []*cli.Command{
			{
				Name:      "send",
				Usage:     "người gửi gốc: tạo nhóm và gửi file",
				ArgsUsage: "[file]",
				HelpName:  "croc group send",
				Flags: []cli.Flag{
					&cli.IntFlag{Name: "expect", Value: 0, Usage: "tự bắt đầu khi đủ N thành viên (0 = chờ nhấn Enter)"},
					&cli.StringFlag{Name: "mode", Value: "p2p", Usage: "cách gửi: seq (origin gửi lần lượt), par (origin gửi song song), p2p (ai có file thì gửi tiếp)"},
					&cli.IntFlag{Name: "slots", Value: 1, Usage: "p2p: mỗi máy gửi cùng lúc tối đa N lượt"},
					&cli.StringFlag{Name: "throttleUpload", Value: "", Usage: "giới hạn tốc độ gửi của MỖI MÁY, ví dụ 500k. Mặc định áp cho cả origin lẫn mọi thành viên khi gửi tiếp (xem --throttle-scope); mỗi máy dùng chung giới hạn cho mọi lượt nó gửi"},
					&cli.StringFlag{Name: "throttle-scope", Value: "all", Usage: "--throttleUpload áp cho ai: all (origin và mọi thành viên) hoặc origin (chỉ origin, thành viên gửi tiếp không giới hạn)"},
					&cli.StringFlag{Name: "log-dir", Value: "logs", Usage: "thư mục ghi log JSONL của lần gửi (\"\" = không ghi log). Xem bảng bằng: croc group report"},
				},
				Action: groupSend,
			},
			{
				Name:      "report",
				Usage:     "đọc log của origin và in bảng kết quả; nhiều lần chạy thì in thêm bảng trung bình",
				ArgsUsage: "[thư mục hoặc file .jsonl ...] (mặc định: logs)",
				HelpName:  "croc group report",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "detail", Usage: "in bảng từng thành viên cho mọi lần chạy"},
					&cli.BoolFlag{Name: "md", Usage: "in bảng dạng Markdown (để dán vào báo cáo)"},
				},
				Action: groupReport,
			},
			{
				Name:     "join",
				Usage:    "thành viên: vào nhóm (mã nhóm trong biến CROC_SECRET) và nhận file",
				HelpName: "croc group join",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "out", Value: ".", Usage: "thư mục lưu file nhận được"},
					&cli.StringFlag{Name: "name", Value: "", Usage: "tên hiển thị trong nhóm (mặc định: tên máy)"},
					// Cờ ẩn, CHỈ ĐỂ DEMO mục 10 của brief: máy này gửi tiếp bản bị sửa 1 byte.
					&cli.BoolFlag{Name: "corrupt-forward", Hidden: true, Usage: "demo: khi gửi tiếp thì cố ý sửa 1 byte"},
				},
				Action: groupJoin,
			},
		},
	}
}

func groupSend(c *cli.Context) error {
	if c.Args().Len() != 1 {
		return errors.New("cần đúng 1 file. Ví dụ: croc group send --expect 3 --mode par .\\phim.mp4")
	}
	setGroupLogLevel(c)
	defer keepStderr()()
	relay := c.String("relay")
	warnPublicRelay(relay)

	start := make(chan struct{}, 1)
	go readEnterPresses(start)
	origin, err := group.NewOrigin(group.OriginConfig{
		RelayAddress:   relay,
		RelayPassword:  determinePass(c),
		FilePath:       c.Args().First(),
		Expect:         c.Int("expect"),
		Mode:           strings.ToLower(c.String("mode")),
		Slots:          c.Int("slots"),
		ThrottleUpload: flagFromAnyLevel(c, "throttleUpload"),
		ThrottleScope:  strings.ToLower(c.String("throttle-scope")),
		ExeName:        filepath.Base(os.Args[0]),
		LogDir:         c.String("log-dir"),
		Out:            os.Stdout,
		Start:          start,
	})
	if err != nil {
		return err
	}
	_, err = origin.Run(c.Context)
	return err
}

func groupReport(c *cli.Context) error {
	return group.Report(os.Stdout, c.Args().Slice(), group.ReportOptions{
		Detail:   c.Bool("detail"),
		Markdown: c.Bool("md"),
	})
}

func groupJoin(c *cli.Context) error {
	code := strings.TrimSpace(os.Getenv("CROC_SECRET"))
	if code == "" {
		return errors.New("chưa có mã nhóm. Trong PowerShell chạy: $env:CROC_SECRET = \"<mã nhóm origin in ra>\" rồi chạy lại")
	}
	setGroupLogLevel(c)
	defer keepStderr()()
	relay := c.String("relay")
	warnPublicRelay(relay)
	result, err := group.RunMember(c.Context, group.MemberConfig{
		RelayAddress:   relay,
		RelayPassword:  determinePass(c),
		Code:           code,
		OutDir:         flagFromAnyLevel(c, "out"),
		Name:           c.String("name"),
		Out:            os.Stdout,
		CorruptForward: c.Bool("corrupt-forward"),
	})
	if err != nil {
		return err
	}
	if result.FilePath == "" {
		return errors.New("nhóm đã kết thúc nhưng máy này chưa nhận được file")
	}
	return nil
}

// setGroupLogLevel: log nội bộ của croc mặc định rất chi tiết (debug). Lệnh
// group chỉ hiện cảnh báo, trừ khi chạy kèm --debug.
func setGroupLogLevel(c *cli.Context) {
	if c.Bool("debug") {
		log.SetLevel("debug")
		return
	}
	log.SetLevel("warn")
}

// keepStderr nhớ os.Stderr hiện tại và trả về hàm để đặt lại. Lý do: croc với
// Quiet = true thay os.Stderr bằng NUL cho cả tiến trình và không đặt lại (F11).
func keepStderr() func() {
	saved := os.Stderr
	return func() { os.Stderr = saved }
}

func warnPublicRelay(relay string) {
	if relay == models.DEFAULT_RELAY {
		fmt.Println("Lưu ý: đang dùng relay công cộng của croc. Trong LAN nên chạy relay trên một laptop và đặt")
		fmt.Println("       $env:CROC_RELAY = \"<IP laptop chạy relay>:9009\" trên mọi máy.")
	}
}

// readEnterPresses: mỗi lần người gửi nhấn Enter thì báo cho origin bắt đầu.
func readEnterPresses(start chan<- struct{}) {
	reader := bufio.NewReader(os.Stdin)
	for {
		if _, err := reader.ReadString('\n'); err != nil {
			return
		}
		select {
		case start <- struct{}{}:
		default:
		}
	}
}

// flagFromAnyLevel lấy giá trị cờ ở cấp lệnh gần nhất mà người dùng ĐÃ ĐẶT.
// Ví dụ --throttleUpload có cả ở cấp ngoài (croc --throttleUpload 500k group
// send ...) lẫn ở lệnh con (croc group send --throttleUpload 500k ...); thư
// viện cli chỉ nhìn cấp gần nhất có định nghĩa cờ, nên phải tự tìm.
func flagFromAnyLevel(c *cli.Context, name string) string {
	for _, level := range c.Lineage() {
		if slices.Contains(level.LocalFlagNames(), name) {
			return level.String(name)
		}
	}
	return c.String(name)
}
