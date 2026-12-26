package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rivo/uniseg"
	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/croc"
	storeapi "github.com/schollz/croc/v11/src/store"
	"github.com/schollz/croc/v11/src/storeclient"
	"github.com/schollz/croc/v11/src/storecrypto"
	"github.com/schollz/croc/v11/src/termui"
	"github.com/schollz/croc/v11/src/utils"
	"github.com/schollz/progressbar/v3"
)

// storedUploadFlags keeps defaults and service configuration shared between
// croc store and the original croc send --store command.
func storedUploadFlags(prefix string) []cli.Flag {
	return []cli.Flag{
		&cli.IntFlag{Name: prefix + "downloads", Value: 1, Usage: "number of verified downloads allowed in stored mode"},
		&cli.StringFlag{Name: prefix + "expiration", Value: "1d", Usage: "stored lifetime after upload (for example 90m, 12h, 3d, or 2w)"},
		&cli.StringFlag{Name: prefix + "url", Value: "https://getcroc.com", Usage: "stored-transfer service origin", EnvVars: []string{"CROC_STORE_URL"}},
	}
}

type storeReceipt struct {
	ID          string    `json:"id"`
	Origin      string    `json:"origin"`
	UploadToken string    `json:"uploadToken"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

func storeReceiptsPath(require bool) (string, error) {
	directory, err := utils.GetConfigDir(require)
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, "store-receipts.json"), nil
}

func readStoreReceipts() ([]storeReceipt, error) {
	path, err := storeReceiptsPath(false)
	if err != nil {
		return nil, err
	}
	bytes, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipts []storeReceipt
	if err = json.Unmarshal(bytes, &receipts); err != nil {
		return nil, err
	}
	now := time.Now()
	active := receipts[:0]
	for _, receipt := range receipts {
		if receipt.ExpiresAt.After(now) {
			active = append(active, receipt)
		}
	}
	return active, nil
}

func writeStoreReceipts(receipts []storeReceipt) error {
	path, err := storeReceiptsPath(true)
	if err != nil {
		return err
	}
	bytes, err := json.MarshalIndent(receipts, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".store-receipts-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	_ = temp.Chmod(0o600)
	if _, err = temp.Write(bytes); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func saveStoreReceipt(receipt storeReceipt) error {
	receipts, err := readStoreReceipts()
	if err != nil {
		return err
	}
	filtered := receipts[:0]
	for _, existing := range receipts {
		if existing.ID != receipt.ID {
			filtered = append(filtered, existing)
		}
	}
	return writeStoreReceipts(append(filtered, receipt))
}

func removeStoreReceipt(id string) error {
	receipts, err := readStoreReceipts()
	if err != nil {
		return err
	}
	filtered := receipts[:0]
	for _, receipt := range receipts {
		if receipt.ID != id {
			filtered = append(filtered, receipt)
		}
	}
	return writeStoreReceipts(filtered)
}

func storedCallbacks(quiet bool, operation string) storeclient.Callbacks {
	output, colorEnabled := termui.Output(os.Stderr)
	return newStyledStoredCallbacks(output, quiet, colorEnabled, operation)
}

func newStoredCallbacks(output io.Writer, quiet bool, operation string) storeclient.Callbacks {
	return newStyledStoredCallbacks(output, quiet, false, operation)
}

func newStyledStoredCallbacks(output io.Writer, quiet, colorEnabled bool, operation string) storeclient.Callbacks {
	lastStatus := ""
	lineWidth := 0
	var bar *progressbar.ProgressBar
	progressFinished := false

	clearLine := func() {
		if lineWidth == 0 {
			return
		}
		fmt.Fprintf(output, "\r%s\r", strings.Repeat(" ", lineWidth))
		lineWidth = 0
	}
	render := func(value string) {
		if lineWidth == 0 {
			fmt.Fprint(output, "\r")
		}
		clearLine()
		fmt.Fprint(output, value)
		lineWidth = uniseg.StringWidth(termui.Plain(value))
	}
	return storeclient.Callbacks{
		Status: func(value string) {
			if quiet || value == lastStatus {
				return
			}
			if bar != nil && !progressFinished && strings.HasPrefix(value, operation+" ") {
				return
			}
			lastStatus = value
			render(styleStoredStatus(value, colorEnabled))
		},
		Progress: func(value storeclient.Progress) {
			if quiet || value.TotalSize == 0 {
				return
			}
			if bar == nil {
				clearLine()
				progressName := fmt.Sprintf("%d files", value.FileCount)
				if value.FileCount == 1 {
					progressName = value.FileName
				}
				description := termui.ProgressDescription(operation+" ", progressName, colorEnabled)
				bar = termui.NewProgress(termui.ProgressConfig{
					Max:          value.TotalSize,
					Description:  description,
					Writer:       output,
					ColorEnabled: colorEnabled,
					Throttle:     100 * time.Millisecond,
					OnCompletion: func() {
						progressFinished = true
						fmt.Fprintln(output)
					},
				})
			}

			current := max(value.TotalBytes, 0)
			current = min(current, value.TotalSize)
			_ = bar.Set64(current)
		},
	}
}

func styleStoredStatus(value string, colorEnabled bool) string {
	if strings.HasPrefix(value, "Encrypted upload complete") ||
		strings.HasPrefix(value, "Verified download committed") {
		return termui.Success(value, colorEnabled)
	}
	for _, marker := range []string{"Hashing ", "Uploading ", "Downloading ", "Verifying "} {
		if !strings.HasPrefix(value, marker) {
			continue
		}
		separator := strings.LastIndex(value, ": ")
		if separator >= 0 {
			return termui.Color(value[:separator+2], termui.Cyan, colorEnabled) +
				termui.Filename(value[separator+2:], colorEnabled)
		}
		return termui.Color(marker, termui.Cyan, colorEnabled) +
			termui.Filename(strings.TrimPrefix(value, marker), colorEnabled)
	}
	return termui.Color(value, termui.Cyan, colorEnabled)
}

func formatStoredSendInstructions(
	expiresAt, browserURL, token, transferID, downloadLimit string,
	colorEnabled bool,
) string {
	return fmt.Sprintf(`%s

%s
    %s

%s
    Run croc, then paste this token:
    %s

%s
    croc --revoke %s
`,
		termui.Success(
			fmt.Sprintf("Stored transfer is encrypted and available until %s or %s.", expiresAt, downloadLimit),
			colorEnabled,
		),
		termui.Emphasis("Browser link:", colorEnabled),
		termui.Secret(browserURL, colorEnabled),
		termui.Emphasis("CLI recipient:", colorEnabled),
		termui.Secret(token, colorEnabled),
		termui.Emphasis("Revoke before download:", colorEnabled),
		termui.Secret(transferID, colorEnabled),
	)
}

func sendStored(c *cli.Context) error {
	if c.Bool("confirm") {
		return errors.New("--confirm is only supported for live transfers; stored transfers cannot compare verification words")
	}

	if c.String("text") != "" || c.Bool("zip") || c.Bool("git") ||
		c.String("exclude") != "" || c.String("exclude-file") != "" {
		return errors.New("stored mode supports regular file arguments only")
	}
	stat, _ := os.Stdin.Stat()
	if stat != nil && (stat.Mode()&os.ModeCharDevice) == 0 && !c.Bool("ignore-stdin") {
		return errors.New("stored mode does not accept stdin; pass regular file paths")
	}
	prefix, command := "store-", "croc send --store"
	if c.Command != nil && c.Command.Name == "store" {
		prefix, command = "", "croc store"
	}
	paths := c.Args().Slice()
	if len(paths) == 0 {
		return fmt.Errorf("must specify file: %s [filename(s)]", command)
	}
	downloads := c.Int(prefix + "downloads")
	if downloads < 1 {
		return fmt.Errorf("--%sdownloads must be positive", prefix)
	}
	expiration, err := storeapi.ParseExpiration(c.String(prefix+"expiration"), false)
	if err != nil {
		return fmt.Errorf("invalid --%sexpiration: %w", prefix, err)
	}

	emit := eventCallback(c)
	callbacks := storedCallbacks(c.Bool("quiet"), "Uploading")
	var files []croc.EventFile
	if emit != nil {
		callbacks = storedEventCallbacks(emit)
		files = storedUploadFiles(paths)
	}
	client := new(storeclient.Client)
	result, err := client.UploadWithOptions(
		c.Context,
		strings.TrimSpace(c.String(prefix+"url")),
		paths,
		storeclient.UploadOptions{Downloads: downloads, Expiration: expiration},
		callbacks,
	)
	if !c.Bool("quiet") {
		fmt.Fprintln(os.Stderr)
	}
	if err != nil {
		return err
	}
	browserURL, err := result.Share.BrowserURL()
	if err != nil {
		return err
	}
	token, err := result.Share.CLIToken()
	if err != nil {
		return err
	}
	if err = saveStoreReceipt(storeReceipt{
		ID:          result.Share.ID,
		Origin:      result.Share.Origin,
		UploadToken: result.UploadToken,
		ExpiresAt:   result.ExpiresAt,
	}); err != nil {
		return fmt.Errorf("save stored-transfer revoke receipt: %w", err)
	}
	if emit != nil {
		emit(storeEvent{
			Type: "store", URL: browserURL, Token: token,
			ExpiresAt: result.ExpiresAt.UTC(), RevokeID: result.Share.ID,
		})
		emitStoredComplete(emit, files)
	}
	downloadLimit := fmt.Sprintf("%d verified downloads", result.Downloads)
	if result.Downloads == 1 {
		downloadLimit = "one verified download"
	}
	output, colorEnabled := termui.Output(os.Stderr)
	fmt.Fprint(output, formatStoredSendInstructions(
		result.ExpiresAt.Local().Format(time.RFC1123),
		browserURL,
		token,
		result.Share.ID,
		downloadLimit,
		colorEnabled,
	))
	if !c.Bool("disable-clipboard") {
		croc.CopyToClipboard(browserURL, c.Bool("quiet"), false)
	}
	if c.Bool("qrcode") {
		croc.ShowReceiveCommandQrCode(browserURL)
	}
	return nil
}

func receiveStored(c *cli.Context, value string) error {
	if c.Bool("confirm") {
		return errors.New("--confirm is only supported for live transfers; stored transfers cannot compare verification words")
	}

	share, err := storecrypto.ParseShare(value)
	if err != nil {
		return err
	}
	if c.Bool("stdout") {
		return errors.New("--stdout is not supported for stored transfers")
	}
	emit := eventCallback(c)
	callbacks := storedCallbacks(c.Bool("quiet"), "Downloading")
	if emit != nil {
		callbacks = storedEventCallbacks(emit)
		emit(croc.PhaseEvent{Type: "phase", Phase: "connecting", Message: "reading the stored transfer"})
	}
	client := new(storeclient.Client)
	manifest, expires, err := client.Inspect(c.Context, share)
	if err != nil {
		return err
	}
	total := int64(0)
	terminalOutput, colorEnabled := termui.Output(os.Stderr)
	fmt.Fprint(terminalOutput, termui.Emphasis("Encrypted stored transfer", colorEnabled))
	if !expires.IsZero() {
		fmt.Fprintf(terminalOutput, " (%s)", termui.Warning(
			"expires "+expires.Local().Format(time.RFC1123),
			colorEnabled,
		))
	}
	fmt.Fprintln(terminalOutput, ":")
	for _, file := range manifest.Files {
		total += file.Size
		fmt.Fprintf(terminalOutput, "  %s  %s\n",
			termui.Filename(file.Name, colorEnabled),
			utils.ByteCountDecimal(file.Size),
		)
	}
	fmt.Fprintf(terminalOutput, "%s %s\n",
		termui.Emphasis("Total:", colorEnabled),
		utils.ByteCountDecimal(total),
	)

	output := c.String("out")
	if output == "" {
		output = "."
	}
	options := storeclient.ReceiveOptions{
		Overwrite: c.Bool("overwrite"),
		Confirm: func(existing []string) error {
			return confirmStoredReceive(c, output, manifest, existing, colorEnabled)
		},
	}
	err = client.ReceiveWithOptions(
		c.Context,
		share,
		manifest,
		output,
		options,
		callbacks,
	)
	if !c.Bool("quiet") {
		fmt.Fprintln(os.Stderr)
	}
	if err == nil && emit != nil {
		emitStoredComplete(emit, storedDownloadFiles(manifest))
	}
	return err
}

func confirmStoredReceive(c *cli.Context, output string, manifest storecrypto.Manifest, existing []string, colorEnabled bool) error {
	emit := eventCallback(c)
	for _, name := range existing {
		destination := filepath.Join(output, name)
		if c.Bool("yes") {
			return fmt.Errorf("destination already exists (use --overwrite): %s", destination)
		}
		if emit != nil {
			emit(croc.PromptEvent{Type: "prompt", Kind: "overwrite", Name: name})
		}
		choice, inputErr := utils.GetInputContext(c.Context, fmt.Sprintf(
			"Replace %s? (y/N) ",
			termui.Filename(destination, colorEnabled),
		))
		if inputErr != nil || !strings.EqualFold(strings.TrimSpace(choice), "y") {
			return errors.New("stored transfer refused")
		}
	}
	if !c.Bool("yes") {
		if emit != nil {
			emit(croc.PromptEvent{Type: "prompt", Kind: "accept", Files: storedDownloadFiles(manifest)})
		}
		choice, inputErr := utils.GetInputContext(c.Context, "Receive these files? (Y/n) ")
		if inputErr != nil {
			return inputErr
		}
		normalized := strings.ToLower(strings.TrimSpace(choice))
		if normalized != "" && normalized != "y" && normalized != "yes" {
			return errors.New("stored transfer refused")
		}
	}
	return nil
}

func revokeStored(c *cli.Context, transferID string) error {
	setDebugLevel(c)
	id := strings.TrimSpace(transferID)
	if id == "" || c.Args().Present() {
		return errors.New("usage: croc --revoke [transfer-id]")
	}
	receipts, err := readStoreReceipts()
	if err != nil {
		return err
	}
	var receipt *storeReceipt
	for index := range receipts {
		if receipts[index].ID == id {
			receipt = &receipts[index]
			break
		}
	}
	if receipt == nil {
		return fmt.Errorf("no unexpired local revoke receipt for %s", id)
	}
	share := storecrypto.Share{
		Origin:    receipt.Origin,
		ID:        receipt.ID,
		MasterKey: make([]byte, storecrypto.KeySize),
	}
	err = new(storeclient.Client).Revoke(c.Context, share, receipt.UploadToken)
	var httpErr *storeclient.HTTPError
	if err != nil && !(errors.As(err, &httpErr) &&
		(httpErr.StatusCode == http.StatusGone || httpErr.StatusCode == http.StatusNotFound)) {
		return err
	}
	if err = removeStoreReceipt(id); err != nil {
		return err
	}
	output, colorEnabled := termui.Output(os.Stderr)
	fmt.Fprintf(output, "%s%s%s\n",
		termui.Success("Stored transfer ", colorEnabled),
		termui.Secret(id, colorEnabled),
		termui.Success(" revoked.", colorEnabled),
	)
	return nil
}
