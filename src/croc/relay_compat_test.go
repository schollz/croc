package croc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLegacyRelayLookupAuthenticatesSenderBeforeSelection(t *testing.T) {
	for _, wrongCode := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty-first-relay", true: "wrong-code-first-relay"}[wrongCode], func(t *testing.T) {
			first := startTestRelay(t, 1)
			second := startTestRelay(t, 1)
			receiveDir := t.TempDir()
			t.Chdir(receiveDir)
			source := filepath.Join(t.TempDir(), "compat.txt")
			payload := []byte("find the authenticated sender across legacy relay pools\n")
			require.NoError(t, os.WriteFile(source, payload, 0o600))
			files, folders, count, err := GetFilesInfo([]string{source}, false, false, nil)
			require.NoError(t, err)
			options := Options{IsSender: true, SharedSecret: "compat-right", RelayAddress: second.address,
				RelayPassword: "pass123", NoPrompt: true, DisableLocal: true, DisableClipboard: true, Curve: "p256", Transport: TransportRelay}
			sender, err := newTestClient(options)
			require.NoError(t, err)
			var wrong *Client
			wrongDone := make(chan error, 1)
			if wrongCode {
				wrongOptions := options
				wrongOptions.SharedSecret, wrongOptions.RelayAddress = "compat-wrong", first.address
				wrong, err = newTestClient(wrongOptions)
				require.NoError(t, err)
				go func() {
					route, connectErr := wrong.connectRelayControl(first.address)
					if connectErr != nil {
						wrongDone <- connectErr
						return
					}
					defer route.connection.Close()
					wrongDone <- wrong.senderWaitForHandshake(route.connection)
				}()
			}
			options.IsSender, options.Transport = false, TransportAuto
			options.RelayAddress = first.address
			options.RelayCandidates = []string{first.address, second.address}
			receiver, err := newTestClient(options)
			require.NoError(t, err)
			defer cancelClients(sender, receiver, wrong)
			results := make(chan error, 2)
			go func() { results <- sender.Send(files, folders, count) }()
			go func() { results <- receiver.Receive() }()
			waitForTransferResults(t, results, 2, 15*time.Second, sender, receiver)
			got, err := os.ReadFile(filepath.Join(receiveDir, "compat.txt"))
			require.NoError(t, err)
			require.Equal(t, payload, got)
			address, _ := receiver.currentRelayControlRoute()
			require.Equal(t, second.address, address)
			if wrongCode {
				select {
				case err := <-wrongDone:
					require.Error(t, err)
				case <-time.After(time.Second):
					t.Fatal("wrong-code sender was not disconnected")
				}
			}
		})
	}
}

func TestLegacyRelayLookupHonorsCancellation(t *testing.T) {
	relay := startTestRelay(t, 1)
	client, err := newTestClient(Options{SharedSecret: "compat-right", RelayAddress: relay.address,
		RelayCandidates: []string{relay.address}, RelayPassword: "pass123", Curve: "p256"})
	require.NoError(t, err)
	defer cancelClients(client)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = client.connectReceiverPublicRelayControl(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func TestLegacyRelayLookupAllowsSlowPrimary(t *testing.T) {
	relay := startTestRelay(t, 1)
	opts := Options{
		IsSender: true, SharedSecret: "compat-right", RelayAddress: relay.address,
		RelayPassword: "pass123", Curve: "p256", Transport: TransportRelay,
	}
	sender, err := newTestClient(opts)
	require.NoError(t, err)
	opts.IsSender = false
	opts.Transport = TransportAuto
	opts.RelayCandidates = []string{relay.address}
	recv, err := newTestClient(opts)
	require.NoError(t, err)
	defer cancelClients(sender, recv)
	sender.localIPLookup = func() ([]string, error) {
		time.Sleep(fallbackRelayCandidateTimeout + 500*time.Millisecond)
		return []string{"127.0.0.1"}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	route, err := sender.connectRelayControlContext(ctx, relay.address)
	require.NoError(t, err)
	defer route.connection.Close()
	done := make(chan error, 1)
	go func() { done <- sender.senderWaitForHandshake(route.connection) }()
	result, err := recv.connectReceiverPublicRelayControl(ctx, relay.address)
	require.NoError(t, err)
	defer result.connection.Close()
	require.True(t, result.probeAuthenticated)
	require.NoError(t, result.connection.Send(handshakeRequest))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("sender still waiting for handshake")
	}
}
