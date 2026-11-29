package linktransfer

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/linksocks/linksocks/linksocks"
	"github.com/linksocks/linktransfer/third_party/croc/src/croc"
	"github.com/linksocks/linktransfer/third_party/croc/src/models"
	"github.com/spf13/cobra"
)

func isRemoteLocalFileError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "local file operation failed:")
}

func newSendCmd(ctx context.Context) *cobra.Command {
	var code string
	var text string
	var zipFolder bool
	var noCompress bool
	var gitIgnore bool
	var exclude []string
	var throttleUpload string
	var yes bool
	var ask bool
	var quiet bool
	var tunnel tunnelOptions

	cmd := &cobra.Command{
		Use:   "send [file-or-dir]...",
		Short: "Send files or folders to another computer",
		Long:  "Send one or more files or folders to another computer.\n\nThe transfer uses the linksocks relay and may establish a direct connection when available.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && text == "" {
				return fmt.Errorf("must specify at least one path, or use --text")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			status := func(format string, args ...any) {
				if !quiet {
					fmt.Fprintf(os.Stderr, format, args...)
				}
			}
			if err := validateThreadCount(tunnel.Threads); err != nil {
				return err
			}
			if code == "" {
				code = getRandomCode()
			}
			fnames := make([]string, 0, len(args)+1)
			for _, a := range args {
				fnames = append(fnames, filepath.Clean(a))
			}
			if text != "" {
				fname, err := writeTempTextFile(text)
				if err != nil {
					return err
				}
				defer os.Remove(fname)
				fnames = append(fnames, fname)
			}

			ops := buildSendOptions(code, text, zipFolder, noCompress, gitIgnore, yes, ask, quiet, exclude, throttleUpload)

			filesInfo, emptyFolders, totalFolders, err := croc.GetFilesInfo(fnames, ops.ZipFolder, ops.GitIgnore, ops.Exclude)
			if err != nil {
				return err
			}
			defer func() {
				for _, file := range filesInfo {
					if file.TempFile {
						_ = os.Remove(filepath.Join(file.FolderSource, file.Name))
					}
				}
			}()

			basePort := relayBasePortFromCode(code, tunnel.Threads)
			relay, err := setupLocalRelay(ctx, basePort, tunnel.Threads, ops.RelayPassword)
			if err != nil {
				return fmt.Errorf("failed to start local relay: %w", err)
			}
			defer relay.close()
			ops.RelayPorts = relay.ports
			ops.RelayAddress = "127.0.0.1:" + relay.ports[0]

			if tunnel.URL == defaultWSURL {
				status("Connecting to public relay server ...\n")
			} else {
				status("Connecting to %s ...\n", tunnel.URL)
			}
			trt, err := startSenderTunnel(relay.ctx, tunnel, code, tokenFromCode(code))
			if err != nil {
				if relayErr := relay.failureError(); relayErr != nil {
					return fmt.Errorf("local relay stopped: %w", relayErr)
				}
				return err
			}
			defer trt.close()

			recvHint := recvCommand(code, tunnel)
			status("\nOn the other computer run:\n  %s\n\n", recvHint)

			// Keep the sender available after a live receiver drops.
			const maxRetries = 3
			var sendErr error
			connectedOnce := false
			waitingForReceiver := false
			attempt := 0
			for {
				select {
				case <-relay.failed:
					return fmt.Errorf("local relay stopped: %w", relay.failureError())
				case <-ctx.Done():
					return ctx.Err()
				default:
				}
				if attempt > 0 {
					if connectedOnce {
						if !waitingForReceiver {
							status("\nReceiver left. Waiting for a new receiver with the same code...\n  %s\n\n", recvHint)
							waitingForReceiver = true
						}
					} else {
						if attempt > maxRetries {
							break
						}
						status("\nTransfer failed (%v). Retrying with the same code (%d/%d)...\n  %s\n\n", sendErr, attempt, maxRetries, recvHint)
					}
				}

				select {
				case <-ctx.Done():
					return ctx.Err()
				default:
				}

				attemptCtx, cancelAttempt := context.WithCancel(relay.ctx)
				client, err := croc.NewCtx(attemptCtx, ops)
				if err != nil {
					cancelAttempt()
					if relayErr := relay.failureError(); relayErr != nil {
						return fmt.Errorf("local relay stopped: %w", relayErr)
					}
					return err
				}

				done := make(chan error, 1)
				go func() {
					done <- client.Send(filesInfo, emptyFolders, totalFolders)
				}()

				receiverDisconnect := watchPeerDisconnect(attemptCtx, trt, "receiver")

				select {
				case sendErr = <-done:
				case peerErr := <-receiverDisconnect:
					sendErr = waitForTransferAfterPeerDisconnect(done, peerErr, cancelAttempt)
				case <-relay.failed:
					cancelAttempt()
					return fmt.Errorf("local relay stopped: %w", relay.failureError())
				case <-ctx.Done():
					cancelAttempt()
					return ctx.Err()
				}
				cancelAttempt()

				if sendErr == nil {
					status("Transfer complete.\n")
					return nil
				}

				if ctx.Err() != nil {
					return ctx.Err()
				}
				if isRemoteLocalFileError(sendErr) {
					return fmt.Errorf("receiver reported a local file operation failure: %w", sendErr)
				}
				if isPermanentTransferError(sendErr) {
					return fmt.Errorf("send failed: %w", sendErr)
				}

				partnerCount := 0
				if trt.partnerCount != nil {
					partnerCount = trt.partnerCount()
				}
				connectedOnce = transferSessionActive(connectedOnce, partnerCount, sendErr)
				if !connectedOnce && attempt >= maxRetries {
					break
				}

				// Peer-gone: short pause then re-open wait. Other errors: backoff.
				delay := 500 * time.Millisecond
				if !connectedOnce {
					base := time.Duration(attempt+1) * time.Second
					jitter := time.Duration(rand.Intn(500)) * time.Millisecond
					delay = base + jitter
				}
				select {
				case <-relay.failed:
					return fmt.Errorf("local relay stopped: %w", relay.failureError())
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(delay):
				}
				attempt++
			}

			if isPeerGoneError(sendErr) {
				return fmt.Errorf("no receiver reconnected after %d attempts (code: %s)", maxRetries+1, code)
			}
			if sendErr != nil && strings.TrimSpace(sendErr.Error()) == "" {
				return fmt.Errorf("send failed")
			}
			return sendErr
		},
	}

	cmd.Flags().StringVarP(&code, "code", "c", "", "Code phrase (random if omitted)")
	cmd.Flags().StringVar(&text, "text", "", "Send text instead of files")
	cmd.Flags().BoolVar(&zipFolder, "zip", false, "Zip folders before sending")
	cmd.Flags().BoolVar(&noCompress, "no-compress", false, "Disable compression during transfer")
	cmd.Flags().BoolVar(&gitIgnore, "git", false, "Respect .gitignore and skip ignored files")
	cmd.Flags().StringSliceVar(&exclude, "exclude", nil, "Exclude files matching any of the comma-separated strings")
	cmd.Flags().StringVar(&throttleUpload, "throttleUpload", "", "Throttle upload speed (e.g. 500k)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Automatically agree to all prompts")
	cmd.Flags().BoolVar(&ask, "ask", false, "Require confirmation on both machines")
	cmd.Flags().BoolVar(&quiet, "quiet", false, "Disable all output")
	addTunnelFlags(cmd, &tunnel)

	return cmd
}

// recvCommand renders the receiver command for the current tunnel settings so
// the printed hint always matches the sender's relay address and port layout.
func recvCommand(code string, t tunnelOptions) string {
	parts := []string{"lt", "recv", quoteShellArg(code)}
	if t.URL != defaultWSURL {
		parts = append(parts, "--url", quoteShellArg(t.URL))
	}
	if t.Threads != defaultThreads {
		parts = append(parts, "--threads", strconv.Itoa(t.Threads))
	}
	if t.DirectMode != "" && t.DirectMode != string(linksocks.DirectModeAuto) {
		parts = append(parts, "--direct-mode", t.DirectMode)
	}
	return strings.Join(parts, " ")
}

// quoteShellArg keeps ordinary arguments compatible with common command shells
// and uses POSIX single-quote escaping when expansion or escaping is possible.
func quoteShellArg(value string) string {
	quoted := strconv.Quote(value)
	if quoted == `"`+value+`"` && !strings.ContainsAny(value, "$`!") {
		return quoted
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func buildSendOptions(code, text string, zipFolder, noCompress, gitIgnore, yes, ask, quiet bool, exclude []string, throttleUpload string) croc.Options {
	ops := croc.Options{IsSender: true}
	applyCommonCrocOptions(&ops)
	ops.SharedSecret = code
	ops.SendingText = text != ""
	ops.RelayPassword = models.DEFAULT_PASSPHRASE
	ops.DisableClipboard = true
	ops.SilenceInstructions = true
	ops.ZipFolder = zipFolder
	ops.NoCompress = noCompress
	ops.GitIgnore = gitIgnore
	ops.Exclude = exclude
	ops.ThrottleUpload = throttleUpload
	ops.NoPrompt = yes
	ops.Ask = ask && !yes
	ops.Quiet = quiet
	return ops
}
