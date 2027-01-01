package storeclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/receivefs"
	"github.com/schollz/croc/v11/src/store"
	"github.com/schollz/croc/v11/src/storecrypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func BenchmarkStoredChunkUploadConcurrency(b *testing.B) {
	const chunks = 4
	path := filepath.Join(b.TempDir(), "upload.bin")
	handle, err := os.Create(path)
	require.NoError(b, err)
	require.NoError(b, handle.Truncate(chunks*storecrypto.ChunkSize))
	require.NoError(b, handle.Close())
	info, err := os.Lstat(path)
	require.NoError(b, err)
	key, err := storecrypto.GenerateKey()
	require.NoError(b, err)
	refs := make([]storecrypto.ChunkRef, chunks)
	for index := range refs {
		refs[index] = storecrypto.ChunkRef{
			ObjectIndex: int64(index), FileIndex: 0, FileChunk: int64(index), PlainSize: storecrypto.ChunkSize,
		}
	}
	client := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		time.Sleep(10 * time.Millisecond)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}}
	result := UploadResult{Share: storecrypto.Share{Origin: "https://store.test", ID: "benchmark", MasterKey: key}}
	file := uploadFile{path: path, info: info, manifest: storecrypto.ManifestFile{Name: "upload.bin", Size: chunks * storecrypto.ChunkSize, ChunkCount: chunks}}

	b.Run("sequential", func(b *testing.B) {
		for iteration := 0; iteration < b.N; iteration++ {
			handle, openErr := os.Open(path)
			if openErr != nil {
				b.Fatal(openErr)
			}
			chunkCipher, cipherErr := storecrypto.NewChunkCipher(key)
			if cipherErr != nil {
				b.Fatal(cipherErr)
			}
			plaintext := make([]byte, storecrypto.ChunkSize)
			ciphertext := make([]byte, 0, storecrypto.ChunkSize+32)
			for chunk, ref := range refs {
				if _, readErr := handle.ReadAt(plaintext, int64(chunk)*storecrypto.ChunkSize); readErr != nil {
					b.Fatal(readErr)
				}
				ciphertext, cipherErr = chunkCipher.Seal(ciphertext, result.Share.ID, ref, plaintext)
				if cipherErr != nil {
					b.Fatal(cipherErr)
				}
				if putErr := client.putWithRetry(context.Background(), "https://store.test/chunk", "", ciphertext); putErr != nil {
					b.Fatal(putErr)
				}
			}
			handle.Close()
		}
	})
	b.Run("four-workers", func(b *testing.B) {
		for iteration := 0; iteration < b.N; iteration++ {
			if _, uploadErr := client.uploadFile(context.Background(), result, file, 0, 1, refs, 0, file.manifest.Size, Callbacks{}); uploadErr != nil {
				b.Fatal(uploadErr)
			}
		}
	})
}

func testStack(t *testing.T) (*Client, string) {
	t.Helper()
	service, err := store.New(store.Config{
		Root:             t.TempDir(),
		MaxTransferBytes: 8 << 20,
		MaxTotalBytes:    32 << 20,
		MinFreeBytes:     1,
		MaxDownloads:     10,
		CreatePerHour:    100,
		MaxActiveUploads: 10,
		DisableRootLock:  true,
	})
	require.NoError(t, err)
	server := httptest.NewServer(service)
	t.Cleanup(func() {
		server.Close()
		require.NoError(t, service.Close())
	})
	return &Client{HTTP: server.Client()}, server.URL
}

func TestUploadInspectReceiveAndConsume(t *testing.T) {
	client, origin := testStack(t)
	input := t.TempDir()
	alpha := filepath.Join(input, "alpha.bin")
	empty := filepath.Join(input, "empty.txt")
	alphaBytes := make([]byte, 2<<20+137)
	for index := range alphaBytes {
		alphaBytes[index] = byte(index % 251)
	}
	require.NoError(t, os.WriteFile(alpha, alphaBytes, 0o600))
	require.NoError(t, os.WriteFile(empty, nil, 0o600))

	result, err := client.Upload(context.Background(), origin, []string{alpha, empty}, Callbacks{})
	require.NoError(t, err)
	assert.False(t, result.ExpiresAt.IsZero())

	manifest, _, err := client.Inspect(context.Background(), result.Share)
	require.NoError(t, err)
	require.Len(t, manifest.Files, 2)
	assert.Equal(t, "alpha.bin", manifest.Files[0].Name)

	output := t.TempDir()
	require.NoError(t, client.Receive(
		context.Background(),
		result.Share,
		manifest,
		output,
		Callbacks{},
	))
	received, err := os.ReadFile(filepath.Join(output, "alpha.bin"))
	require.NoError(t, err)
	assert.Equal(t, alphaBytes, received)
	info, err := os.Stat(filepath.Join(output, "empty.txt"))
	require.NoError(t, err)
	assert.Zero(t, info.Size())

	_, _, err = client.Inspect(context.Background(), result.Share)
	var httpErr *HTTPError
	require.True(t, errors.As(err, &httpErr))
	assert.Equal(t, http.StatusGone, httpErr.StatusCode)
}

func TestUploadReplacesUnicodeSpacesInNames(t *testing.T) {
	client, origin := testStack(t)
	input := filepath.Join(t.TempDir(), "two\u00a0spaces.txt")
	require.NoError(t, os.WriteFile(input, []byte("x"), 0o600))
	result, err := client.Upload(context.Background(), origin, []string{input}, Callbacks{})
	require.NoError(t, err)
	manifest, _, err := client.Inspect(context.Background(), result.Share)
	require.NoError(t, err)
	assert.Equal(t, "two spaces.txt", manifest.Files[0].Name)

	plain := filepath.Join(t.TempDir(), "two spaces.txt")
	require.NoError(t, os.WriteFile(plain, []byte("y"), 0o600))
	_, err = client.Upload(context.Background(), origin, []string{input, plain}, Callbacks{})
	assert.ErrorContains(t, err, "duplicate stored-transfer filename")
}

func TestUploadRejectsSourceChangedAfterHashing(t *testing.T) {
	client, origin := testStack(t)
	for _, test := range []struct {
		name, before, after, status string
	}{
		{"rewritten after hashing", "original", "modified", "Reserving"},
		{"grown before hashing", "original", "original and more", "Hashing"},
		{"empty file grown before hashing", "", "no longer empty", "Hashing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "data.txt")
			require.NoError(t, os.WriteFile(source, []byte(test.before), 0600))
			earlier := time.Now().Add(-time.Hour)
			require.NoError(t, os.Chtimes(source, earlier, earlier))

			changed := false
			result, err := client.Upload(t.Context(), origin, []string{source}, Callbacks{Status: func(status string) {
				if !changed && strings.HasPrefix(status, test.status) {
					changed = true
					require.NoError(t, os.WriteFile(source, []byte(test.after), 0600))
				}
			}})
			require.True(t, changed)
			require.ErrorContains(t, err, "source changed")
			_, _, err = client.Inspect(t.Context(), result.Share)
			var httpErr *HTTPError
			require.ErrorAs(t, err, &httpErr)
			require.Equal(t, http.StatusGone, httpErr.StatusCode)
		})
	}
}

func TestStoredUploadRejectsReplacedSource(t *testing.T) {
	client, origin := testStack(t)
	for _, test := range []struct {
		name, before, after, status string
	}{
		{"replaced after hashing", "original", "modified", "Reserving"},
		{"replaced before hashing", "original", "modified", "Hashing"},
		{"empty file replaced", "", "", "Reserving"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "data.txt")
			require.NoError(t, os.WriteFile(source, []byte(test.before), 0600))
			before, err := os.Stat(source)
			require.NoError(t, err)

			replaced, chunkSent := false, false
			result, err := client.Upload(t.Context(), origin, []string{source}, Callbacks{
				Status: func(status string) {
					if !replaced && strings.HasPrefix(status, test.status) {
						replaced = true
						require.NoError(t, os.WriteFile(source+".new", []byte(test.after), 0600))
						require.NoError(t, os.Chtimes(source+".new", before.ModTime(), before.ModTime()))
						require.NoError(t, os.Rename(source+".new", source))
					}
				},
				Progress: func(Progress) { chunkSent = true },
			})
			require.True(t, replaced)
			require.ErrorContains(t, err, "source changed")
			require.False(t, chunkSent)
			_, _, err = client.Inspect(t.Context(), result.Share)
			var httpErr *HTTPError
			require.ErrorAs(t, err, &httpErr)
			require.Equal(t, http.StatusGone, httpErr.StatusCode)
		})
	}
}

func TestStoredReceivePreservesDestinationCreatedAfterApproval(t *testing.T) {
	client, origin := testStack(t)
	ctx := t.Context()
	source := filepath.Join(t.TempDir(), "payload.txt")
	require.NoError(t, os.WriteFile(source, []byte("incoming"), 0600))
	result, err := client.Upload(ctx, origin, []string{source}, Callbacks{})
	require.NoError(t, err)
	manifest, _, err := client.Inspect(ctx, result.Share)
	require.NoError(t, err)

	output := t.TempDir()
	destination := filepath.Join(output, "payload.txt")
	options := ReceiveOptions{Confirm: func(existing []string) error {
		require.Empty(t, existing)
		return os.WriteFile(destination, []byte("keep"), 0600)
	}}
	err = client.ReceiveWithOptions(ctx, result.Share, manifest, output, options, Callbacks{})
	require.ErrorIs(t, err, os.ErrExist)
	require.Equal(t, []byte("keep"), mustReadFile(t, destination))

	options.Confirm = func(existing []string) error {
		require.Equal(t, []string{"payload.txt"}, existing)
		return nil
	}
	require.NoError(t, client.ReceiveWithOptions(ctx, result.Share, manifest, output, options, Callbacks{}))
	require.Equal(t, []byte("incoming"), mustReadFile(t, destination))
}

func TestStoredReceiveRenameRechecksIdenticalFileOnResume(t *testing.T) {
	client, origin := testStack(t)
	source, output := t.TempDir(), t.TempDir()
	paths := []string{filepath.Join(source, "same.txt"), filepath.Join(source, "next.txt")}
	for _, path := range paths {
		require.NoError(t, os.WriteFile(path, []byte("incoming"), 0600))
	}
	result, err := client.Upload(t.Context(), origin, paths, Callbacks{})
	require.NoError(t, err)
	manifest, _, err := client.Inspect(t.Context(), result.Share)
	require.NoError(t, err)

	destination := filepath.Join(output, "same.txt")
	require.NoError(t, os.WriteFile(destination, []byte("incoming"), 0600))
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	options := ReceiveOptions{Rename: true}
	err = client.ReceiveWithOptions(ctx, result.Share, manifest, output, options, Callbacks{Status: func(status string) {
		if status == "Downloading next.txt" {
			interrupt()
		}
	}})
	require.ErrorIs(t, err, context.Canceled)

	require.NoError(t, os.WriteFile(destination, []byte("edited"), 0600))
	require.NoError(t, client.ReceiveWithOptions(t.Context(), result.Share, manifest, output, options, Callbacks{}))
	require.Equal(t, []byte("edited"), mustReadFile(t, destination))
	require.Equal(t, []byte("incoming"), mustReadFile(t, filepath.Join(output, "same (1).txt")))
}

func TestStoredRenameCleansOnlyInterruptedPart(t *testing.T) {
	client, origin := testStack(t)
	const contents = "incoming"
	source := filepath.Join(t.TempDir(), "data")
	require.NoError(t, os.WriteFile(source, []byte(contents), 0600))
	for _, scenario := range []string{"interrupted", "changed", "untracked"} {
		t.Run(scenario, func(t *testing.T) {
			output := t.TempDir()
			result, err := client.Upload(t.Context(), origin, []string{source}, Callbacks{})
			require.NoError(t, err)
			manifest, _, err := client.Inspect(t.Context(), result.Share)
			require.NoError(t, err)
			part := filepath.Join(output, ".data.croc-"+result.Share.ID+".part")
			options := ReceiveOptions{Rename: true}
			if scenario != "untracked" {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				err = client.ReceiveWithOptions(ctx, result.Share, manifest, output, options, Callbacks{
					Status: func(status string) {
						if status == "Downloading data" {
							cancel()
						}
					},
				})
				require.ErrorIs(t, err, context.Canceled)
				require.FileExists(t, part)
			}
			if scenario != "interrupted" {
				require.NoError(t, os.WriteFile(part, []byte("personal"), 0600))
				earlier := time.Now().Add(-time.Hour)
				require.NoError(t, os.Chtimes(part, earlier, earlier))
			}
			dst := filepath.Join(output, "data")
			require.NoError(t, os.WriteFile(dst, []byte(contents), 0600))
			require.NoError(t, client.ReceiveWithOptions(t.Context(), result.Share, manifest, output, options, Callbacks{}))
			require.Equal(t, contents, string(mustReadFile(t, dst)))
			if scenario == "interrupted" {
				require.NoFileExists(t, part)
			} else {
				require.Equal(t, "personal", string(mustReadFile(t, part)))
			}
		})
	}
}

func TestSenderRevocation(t *testing.T) {
	client, origin := testStack(t)
	file := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(file, []byte("secret"), 0o600))
	result, err := client.Upload(context.Background(), origin, []string{file}, Callbacks{})
	require.NoError(t, err)
	require.NoError(t, client.Revoke(
		context.Background(),
		result.Share,
		result.UploadToken,
	))

	_, _, err = client.Inspect(context.Background(), result.Share)
	var httpErr *HTTPError
	require.True(t, errors.As(err, &httpErr))
	assert.Equal(t, http.StatusGone, httpErr.StatusCode)
}

func TestUploadWithMultipleDownloadsRemainsAvailableUntilLastCommit(t *testing.T) {
	client, origin := testStack(t)
	file := filepath.Join(t.TempDir(), "shared.txt")
	require.NoError(t, os.WriteFile(file, []byte("shared three times"), 0o600))
	result, err := client.UploadWithDownloads(
		context.Background(),
		origin,
		[]string{file},
		3,
		Callbacks{},
	)
	require.NoError(t, err)
	assert.Equal(t, 3, result.Downloads)

	for range 3 {
		manifest, _, inspectErr := client.Inspect(context.Background(), result.Share)
		require.NoError(t, inspectErr)
		output := t.TempDir()
		require.NoError(t, client.Receive(
			context.Background(),
			result.Share,
			manifest,
			output,
			Callbacks{},
		))
		assert.Equal(t, []byte("shared three times"), mustReadFile(t, filepath.Join(output, "shared.txt")))
	}

	_, _, err = client.Inspect(context.Background(), result.Share)
	var httpErr *HTTPError
	require.True(t, errors.As(err, &httpErr))
	assert.Equal(t, http.StatusGone, httpErr.StatusCode)
}

func TestUploadRejectsNonPositiveDownloadCount(t *testing.T) {
	client, origin := testStack(t)
	_, err := client.UploadWithDownloads(
		context.Background(), origin, []string{"unused"}, 0, Callbacks{},
	)
	assert.ErrorContains(t, err, "must be positive")
}

func TestDefaultUploadOmitsDownloadFieldForOlderServers(t *testing.T) {
	var declaration map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		require.NoError(t, json.NewDecoder(request.Body).Decode(&declaration))
		response.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(response).Encode(createResponse{
			ID:              storecrypto.EncodeBase64URL(make([]byte, storecrypto.TransferIDLen)),
			UploadToken:     storecrypto.EncodeBase64URL(make([]byte, 32)),
			UploadExpiresAt: time.Now().Add(time.Hour),
			ChunkSize:       storecrypto.ChunkSize,
		}))
	}))
	t.Cleanup(server.Close)
	master, err := storecrypto.GenerateKey()
	require.NoError(t, err)
	result, err := (&Client{HTTP: server.Client()}).createUpload(
		context.Background(),
		server.URL,
		master,
		preparedUpload{manifestJSON: []byte("{}")},
		1,
		Callbacks{},
	)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Downloads)
	_, declared := declaration["downloads"]
	assert.False(t, declared)
	_, declared = declaration["expiresSeconds"]
	assert.False(t, declared)
}

func TestUploadWithCustomExpirationUsesCompletionExpiration(t *testing.T) {
	client, origin := testStack(t)
	file := filepath.Join(t.TempDir(), "custom-expiration.txt")
	require.NoError(t, os.WriteFile(file, []byte("temporary"), 0o600))
	started := time.Now()
	result, err := client.UploadWithOptions(
		context.Background(),
		origin,
		[]string{file},
		UploadOptions{Downloads: 1, Expiration: 90 * time.Minute},
		Callbacks{},
	)
	require.NoError(t, err)
	assert.WithinDuration(t, started.Add(90*time.Minute), result.ExpiresAt, 5*time.Second)
}

func TestUploadRejectsExpirationBelowOneMinute(t *testing.T) {
	client, origin := testStack(t)
	_, err := client.UploadWithOptions(
		context.Background(), origin, []string{"unused"},
		UploadOptions{Downloads: 1, Expiration: 59 * time.Second}, Callbacks{},
	)
	assert.ErrorContains(t, err, "at least one minute")
}

func TestCustomExpirationFailsAgainstStrictOldServerButDefaultStillWorks(t *testing.T) {
	type oldCreateRequest struct {
		Protocol       string  `json:"protocol"`
		ManifestBytes  int64   `json:"manifestBytes"`
		ChunkBytes     []int64 `json:"chunkBytes"`
		RedeemVerifier string  `json:"redeemVerifier"`
		Files          int     `json:"files"`
		PlaintextBytes int64   `json:"plaintextBytes"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		decoder := json.NewDecoder(request.Body)
		decoder.DisallowUnknownFields()
		var declaration oldCreateRequest
		if err := decoder.Decode(&declaration); err != nil {
			http.Error(response, "invalid stored-transfer request", http.StatusBadRequest)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(response).Encode(createResponse{
			ID:              storecrypto.EncodeBase64URL(make([]byte, storecrypto.TransferIDLen)),
			UploadToken:     storecrypto.EncodeBase64URL(make([]byte, 32)),
			UploadExpiresAt: time.Now().Add(time.Hour),
			ChunkSize:       storecrypto.ChunkSize,
		}))
	}))
	t.Cleanup(server.Close)
	client := &Client{HTTP: server.Client()}
	master, err := storecrypto.GenerateKey()
	require.NoError(t, err)
	prepared := preparedUpload{manifestJSON: []byte("{}")}

	_, err = client.createUploadWithOptions(
		context.Background(), server.URL, master, prepared,
		UploadOptions{Downloads: 1, Expiration: 2 * 24 * time.Hour}, Callbacks{},
	)
	var httpErr *HTTPError
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusBadRequest, httpErr.StatusCode)

	_, err = client.createUpload(
		context.Background(), server.URL, master, prepared, 1, Callbacks{},
	)
	require.NoError(t, err)
}

func TestReceiveRenewsAnExpiredPersistedClaim(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	service, err := store.New(store.Config{
		Root:             t.TempDir(),
		MaxTransferBytes: 8 << 20,
		MaxTotalBytes:    32 << 20,
		MinFreeBytes:     1,
		CreatePerHour:    100,
		MaxActiveUploads: 10,
		Now:              func() time.Time { return now },
		DisableRootLock:  true,
	})
	require.NoError(t, err)
	server := httptest.NewServer(service)
	t.Cleanup(func() {
		server.Close()
		require.NoError(t, service.Close())
	})
	client := &Client{HTTP: server.Client()}
	input := filepath.Join(t.TempDir(), "resume.txt")
	require.NoError(t, os.WriteFile(input, []byte("resume me"), 0o600))
	result, err := client.Upload(context.Background(), server.URL, []string{input}, Callbacks{})
	require.NoError(t, err)
	manifest, _, err := client.Inspect(context.Background(), result.Share)
	require.NoError(t, err)
	staleClaim, err := client.claim(context.Background(), result.Share)
	require.NoError(t, err)

	output := t.TempDir()
	manifestBytes, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, writeState(
		filepath.Join(output, ".croc-store-"+result.Share.ID+".json"),
		downloadState{
			Version:      storecrypto.Version,
			ID:           result.Share.ID,
			ManifestHash: storecrypto.EncodedSHA256(manifestBytes),
			ClaimToken:   staleClaim,
			Completed:    make(map[int64]bool),
			Renamed:      make(map[string]bool),
		},
	))
	now = now.Add(31 * time.Minute)

	require.NoError(t, client.Receive(
		context.Background(),
		result.Share,
		manifest,
		output,
		Callbacks{},
	))
	assert.Equal(t, []byte("resume me"), mustReadFile(t, filepath.Join(output, "resume.txt")))
}

func TestStoredStateAtomicWriteReplacesSymlinkWithoutFollowingIt(t *testing.T) {
	output := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside-state.json")
	require.NoError(t, os.WriteFile(outside, []byte("keep"), 0o600))
	statePath := filepath.Join(output, ".croc-store-state.json")
	if err := os.Symlink(outside, statePath); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	root, err := receivefs.OpenRoot(output)
	require.NoError(t, err)
	defer root.Close()
	state := downloadState{Version: storecrypto.Version, Completed: map[int64]bool{}, Renamed: map[string]bool{}}
	require.NoError(t, writeStateRoot(root, filepath.Base(statePath), state))
	assert.Equal(t, []byte("keep"), mustReadFile(t, outside))
	info, err := os.Lstat(statePath)
	require.NoError(t, err)
	assert.Zero(t, info.Mode()&os.ModeSymlink)
}

func TestStoredFinalRenameReplacesSymlinkWithoutFollowingIt(t *testing.T) {
	output := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("keep"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(output, "payload.part"), []byte("payload"), 0o600))
	if err := os.Symlink(outside, filepath.Join(output, "payload.txt")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	root, err := receivefs.OpenRoot(output)
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, installVerifiedFile(
		context.Background(),
		storecrypto.ManifestFile{
			Name: "payload.txt", SHA256: storecrypto.EncodedSHA256([]byte("payload")), Modified: time.Now(),
		},
		"payload.part",
		root,
		true,
		Callbacks{},
	))
	assert.Equal(t, []byte("keep"), mustReadFile(t, outside))
	assert.Equal(t, []byte("payload"), mustReadFile(t, filepath.Join(output, "payload.txt")))
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	bytes, err := os.ReadFile(path)
	require.NoError(t, err)
	return bytes
}
