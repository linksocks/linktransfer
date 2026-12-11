package linktransfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/croc"
	"github.com/linksocks/linktransfer/third_party/croc/src/models"
	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
	"github.com/spf13/cobra"
)

func normalizeRecvError(code string, err error) error {
	if err == nil {
		return nil
	}

	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "socks connect tcp") ||
		strings.Contains(msg, "dial tcp 127.0.0.1:0") ||
		strings.Contains(msg, "could not connect to localhost:") ||
		strings.Contains(msg, "bad password") ||
		strings.Contains(msg, "message authentication failed") {
		return fmt.Errorf("unable to connect to sender. Check that the code is correct and the sender is still waiting. (code: %s)", code)
	}

	return err
}

func resolveRecvCode(flagCode string, args []string, envCode string) (string, error) {
	code := flagCode
	if len(args) == 1 {
		code = args[0]
	}
	if code == "" {
		code = envCode
	}
	if code == "" {
		return "", fmt.Errorf("missing code (provide as argument or set CROC_SECRET)")
	}
	return code, nil
}

// isLocalWriteError reports receiver-side filesystem errors that reconnecting
// cannot resolve, for example a directory where the file must be written.
func isLocalWriteError(err error) bool {
	if err == nil {
		return false
	}
	var fileErr *croc.FileOperationError
	if errors.As(err, &fileErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "could not create ") ||
		strings.Contains(msg, "could not truncate ") ||
		strings.Contains(msg, "could not write ") ||
		strings.Contains(msg, "could not close ")
}
func isPermanentTransferError(err error) bool {
	if err == nil {
		return false
	}
	if isLocalWriteError(err) || isRemoteLocalFileError(err) || errors.Is(err, errTransferDidNotStop) {
		return true
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, reason := range []string{"refusing files", "refused files", "password mismatch", "bad password", "message authentication failed", "unencrypted communication rejected", "invalid path detected", "invalid filename detected", "invalid empty folder path detected", "unsupported algorithm:", "file checksum does not match sender", "invalid data frame", "invalid data chunk range", "invalid file request", "conflicting output path", "invalid transfer approval"} {
		if strings.Contains(msg, reason) {
			return true
		}
	}
	return false
}

func isPeerGoneError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || isWindowsPeerDisconnectError(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "disconnected") ||
		strings.Contains(msg, "peer left") ||
		strings.Contains(msg, "sender is gone") ||
		strings.Contains(msg, "receiver is gone") ||
		strings.Contains(msg, "use of closed network connection") ||
		strings.Contains(msg, "connection reset by peer") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "unexpected eof")
}

func isWindowsPeerDisconnectError(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == syscall.Errno(10053) || errno == syscall.Errno(10054)
}

func transferSessionActive(active bool, partnerCount int, err error) bool {
	return active || partnerCount > 0 || isPeerGoneError(err)
}

func transferResultAfterPeerDisconnect(peerErr, transferErr error) error {
	if transferErr == nil {
		return nil
	}
	if errors.Is(transferErr, context.Canceled) {
		return peerErr
	}
	return transferErr
}

const peerDisconnectGracePeriod = 3 * time.Second

var errTransferDidNotStop = errors.New("previous transfer did not stop after cancellation")

func cancelAndWaitForTransfer(done <-chan error, cancel context.CancelFunc) error {
	cancel()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errTransferDidNotStop
	}
}

func waitForTransferAfterPeerDisconnect(done <-chan error, peerErr error, cancel context.CancelFunc) error {
	select {
	case transferErr := <-done:
		return transferResultAfterPeerDisconnect(peerErr, transferErr)
	case <-time.After(peerDisconnectGracePeriod):
		cancel()
		select {
		case transferErr := <-done:
			return transferResultAfterPeerDisconnect(peerErr, transferErr)
		case <-time.After(time.Second):
			return errors.Join(errTransferDidNotStop, peerErr)
		}
	}
}

func recvRetryMessage(err error) string {
	if isPeerGoneError(err) {
		return "Sender left the transfer."
	}
	return "Sender is not available yet."
}

// waitPeerReady blocks until the tunnel reports at least one partner or ctx is cancelled.
// Returns true if a partner appeared, false if ctx was cancelled or timed out.
func waitPeerReady(ctx context.Context, trt *tunnelRuntime, timeout time.Duration) bool {
	if trt == nil || trt.partnerCount == nil {
		return true
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.After(timeout)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline:
			return false
		case <-ticker.C:
			if trt.partnerCount() > 0 {
				return true
			}
		}
	}
}

// watchPeerDisconnect reports when a previously-seen tunnel partner disappears.
// peerLabel is used only in the returned error ("sender" / "receiver").
func watchPeerDisconnect(ctx context.Context, trt *tunnelRuntime, peerLabel string, initiallySeen bool) <-chan error {
	if trt == nil || trt.partnerCount == nil {
		return nil
	}
	if peerLabel == "" {
		peerLabel = "peer"
	}

	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		currentDisconnect := func() <-chan struct{} {
			if trt.disconnected == nil {
				return nil
			}
			ch := trt.disconnected()
			if ch == nil {
				return nil
			}
			select {
			case <-ch:
				return nil
			default:
				return ch
			}
		}

		partnerCount := trt.partnerCount()
		seenPartner := initiallySeen || partnerCount > 0
		var lostSince time.Time
		if seenPartner && partnerCount == 0 {
			lostSince = time.Now()
		}
		discCh := currentDisconnect()

		for {
			select {
			case <-ctx.Done():
				return
			case <-discCh:
				if seenPartner {
					done <- fmt.Errorf("%s is gone (tunnel closed)", peerLabel)
					return
				}
				discCh = nil
			case <-ticker.C:
				count := trt.partnerCount()
				if count > 0 {
					seenPartner = true
					lostSince = time.Time{}
					continue
				}
				if seenPartner {
					if lostSince.IsZero() {
						lostSince = time.Now()
						continue
					}
					if time.Since(lostSince) < 2*time.Second {
						continue
					}
					done <- fmt.Errorf("%s is gone", peerLabel)
					return
				}
				if discCh == nil {
					discCh = currentDisconnect()
				}
			}
		}
	}()
	return done
}

func newRecvCmd(ctx context.Context) *cobra.Command {
	var out string
	var code string
	var overwrite bool
	var preservePermissions bool
	var stdout bool
	var yes bool
	var ask bool
	var quiet bool
	var maxArchiveFileSize = "10GiB"
	var maxArchiveBytes = "50GiB"
	var maxArchiveSize = "50GiB"
	var maxArchiveEntries = utils.DefaultMaxArchiveEntries
	var tunnel tunnelOptions

	cmd := &cobra.Command{
		Use:   "recv [code]",
		Short: "Receive files or folders from another computer",
		Long:  "Receive files or folders from another computer using a transfer code.\n\nUse --out to choose the destination and --overwrite to skip existing-file prompts. ZIP archives are limited to 50GiB compressed size, 10GiB per expanded file, 50GiB total expanded size, and 100000 entries by default; adjust with --max-archive-bytes, --max-archive-file-size, --max-archive-size, and --max-archive-entries.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (runErr error) {
			status := func(format string, args ...any) {
				if !quiet {
					fmt.Fprintf(os.Stderr, format, args...)
				}
			}
			if err := validateThreadCount(tunnel.Threads); err != nil {
				return err
			}
			maxArchiveFileBytes, err := parseByteSize(maxArchiveFileSize)
			if err != nil {
				return fmt.Errorf("invalid --max-archive-file-size: %w", err)
			}
			maxArchiveTotalBytes, err := parseByteSize(maxArchiveSize)
			if err != nil {
				return fmt.Errorf("invalid --max-archive-size: %w", err)
			}
			maxArchiveCompressedBytes, err := parseByteSize(maxArchiveBytes)
			if err != nil {
				return fmt.Errorf("invalid --max-archive-bytes: %w", err)
			}
			if maxArchiveEntries <= 0 {
				return fmt.Errorf("--max-archive-entries must be positive")
			}
			resolvedCode, err := resolveRecvCode(code, args, os.Getenv("CROC_SECRET"))
			if err != nil {
				return err
			}
			code = resolvedCode

			if tunnel.URL == defaultWSURL {
				status("Connecting to public relay server ...\n")
			} else {
				status("Connecting to %s ...\n", tunnel.URL)
			}
			trt, err := startReceiverTunnel(ctx, tunnel, code, tokenFromCode(code))
			if err != nil {
				return err
			}
			defer trt.close()
			status("Tunnel ready, connecting to sender...\n")

			ops := buildRecvOptions(code, tunnel.Threads, stdout, yes, ask, quiet)
			ops.ResumeState = &croc.ResumeState{}
			defer func() {
				runErr = errors.Join(runErr, ops.ResumeState.Close())
			}()
			ops.PreservePermissions = preservePermissions
			ops.MaxArchiveFileBytes = maxArchiveFileBytes
			ops.MaxArchiveBytes = maxArchiveCompressedBytes
			ops.MaxArchiveTotalBytes = maxArchiveTotalBytes
			ops.MaxArchiveEntries = maxArchiveEntries
			if out != "" {
				if err := os.MkdirAll(out, 0o755); err != nil {
					return fmt.Errorf("create output directory: %w", err)
				}
				originalWD, err := os.Getwd()
				if err != nil {
					return fmt.Errorf("get working directory: %w", err)
				}
				if err := os.Chdir(out); err != nil {
					return err
				}
				defer func() {
					if err := os.Chdir(originalWD); err != nil {
						runErr = errors.Join(runErr, fmt.Errorf("restore working directory: %w", err))
					}
				}()
			}
			// Connection setup has a bounded retry budget; an interrupted session waits for reconnection.
			const maxConnectRetries = 3
			var recvErr error
			connectedOnce := false
			waitingForSender := false
			attempt := 0

			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				default:
				}

				if attempt > 0 {
					if connectedOnce {
						if !waitingForSender {
							status("\nWaiting for sender to reconnect...\n")
							waitingForSender = true
						}
					} else {
						if attempt > maxConnectRetries {
							break
						}
						status("\nWaiting for sender to be ready...\n")
					}
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if !waitPeerReady(ctx, trt, 15*time.Second) {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						status("Sender not detected, attempting reconnect...\n")
					}
				}

				if trt.awaitTransport != nil {
					if err := trt.awaitTransport(ctx); err != nil {
						return err
					}
				}

				attemptCtx, cancelAttempt := context.WithCancel(ctx)
				configureRecvAttemptOptions(&ops, overwrite, connectedOnce)
				client, err := croc.NewCtx(attemptCtx, ops)
				if err != nil {
					cancelAttempt()
					return normalizeRecvError(code, err)
				}

				done := make(chan error, 1)
				senderPresent := trt.partnerCount != nil && trt.partnerCount() > 0
				senderDisconnect := watchPeerDisconnect(attemptCtx, trt, "sender", senderPresent)
				go func() {
					done <- client.Receive()
				}()

				select {
				case recvErr = <-done:
				case peerErr := <-senderDisconnect:
					recvErr = waitForTransferAfterPeerDisconnect(done, peerErr, cancelAttempt)
				case <-ctx.Done():
					return errors.Join(ctx.Err(), cancelAndWaitForTransfer(done, cancelAttempt))
				}
				cancelAttempt()

				if recvErr == nil {
					writeTransferComplete(os.Stderr)
					return nil
				}

				if ctx.Err() != nil {
					return ctx.Err()
				}

				if ops.ResumeState.StdoutStarted() {
					return fmt.Errorf("receive failed after stdout output started; cannot retry without risking duplicate data: %w", recvErr)
				}

				// A local filesystem failure will not heal by reconnecting.
				if isPermanentTransferError(recvErr) {
					return fmt.Errorf("receive failed: %w", recvErr)
				}

				partnerCount := 0
				if trt.partnerCount != nil {
					partnerCount = trt.partnerCount()
				}
				connectedOnce = transferSessionActive(connectedOnce, partnerCount, recvErr)

				if !connectedOnce && attempt >= maxConnectRetries {
					break
				}

				backoffAttempt := attempt + 1
				if connectedOnce {
					backoffAttempt = 1
				}
				base := time.Duration(backoffAttempt) * time.Second
				jitter := time.Duration(rand.Intn(500)) * time.Millisecond
				delay := base + jitter
				if connectedOnce {
					if !waitingForSender {
						status("\n%s\n", recvRetryMessage(recvErr))
						waitingForSender = true
					}
				} else {
					status("\n%s Retrying in %s (%d/%d)...\n", recvRetryMessage(recvErr), delay.Round(time.Millisecond), attempt+1, maxConnectRetries)
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(delay):
				}
				attempt++
			}

			status("\n")
			if isPeerGoneError(recvErr) {
				return fmt.Errorf("transfer interrupted: sender left (code: %s)", code)
			}
			if recvErr == nil {
				recvErr = errors.New("receive failed")
			}
			return fmt.Errorf("receive failed after %d attempts: %w", maxConnectRetries+1, normalizeRecvError(code, recvErr))
		},
	}

	cmd.Flags().StringVar(&out, "out", ".", "Output folder")
	cmd.Flags().StringVarP(&code, "code", "c", "", "Code phrase")
	cmd.Flags().BoolVar(&overwrite, "overwrite", false, "Overwrite existing files without prompting")
	cmd.Flags().BoolVar(&preservePermissions, "preserve-permissions", false, "Preserve source file permission bits after successful transfer")
	cmd.Flags().StringVar(&maxArchiveFileSize, "max-archive-file-size", maxArchiveFileSize, "Maximum expanded size of one file in a received ZIP archive")
	cmd.Flags().StringVar(&maxArchiveBytes, "max-archive-bytes", maxArchiveBytes, "Maximum compressed size of a received ZIP archive")
	cmd.Flags().StringVar(&maxArchiveSize, "max-archive-size", maxArchiveSize, "Maximum total expanded size of a received ZIP archive")
	cmd.Flags().IntVar(&maxArchiveEntries, "max-archive-entries", maxArchiveEntries, "Maximum number of entries in a received ZIP archive")
	cmd.Flags().BoolVar(&stdout, "stdout", false, "Write received content to stdout instead of files")
	cmd.Flags().BoolVar(&yes, "yes", false, "Overwrite existing files and skip local --ask confirmation")
	cmd.Flags().BoolVar(&ask, "ask", false, "Confirm the sender machine before receiving")
	cmd.Flags().BoolVar(&quiet, "quiet", false, "Suppress progress output (confirmation prompts remain visible)")
	addTunnelFlags(cmd, &tunnel)

	return cmd
}

func configureRecvAttemptOptions(ops *croc.Options, overwrite, connectedOnce bool) {
	ops.Overwrite = overwrite || ops.Overwrite
	ops.AutoResume = connectedOnce
}

func buildRecvOptions(code string, threads int, stdout, yes, ask, quiet bool) croc.Options {
	ops := croc.Options{IsSender: false}
	applyCommonCrocOptions(&ops)
	ops.SharedSecret = code
	ops.RelayPassword = models.DEFAULT_PASSPHRASE
	ops.RelayPorts = relayPortsFromCode(code, threads)
	ops.RelayAddress = "localhost:" + ops.RelayPorts[0]
	ops.NoPrompt = true
	ops.Ask = ask && !yes
	ops.Overwrite = yes
	ops.Quiet = quiet
	ops.Stdout = stdout
	ops.SilenceInstructions = true
	ops.MaxArchiveFileBytes = utils.DefaultMaxArchiveFileBytes
	ops.MaxArchiveBytes = utils.DefaultMaxArchiveBytes
	ops.MaxArchiveTotalBytes = utils.DefaultMaxArchiveTotalBytes
	ops.MaxArchiveEntries = utils.DefaultMaxArchiveEntries
	return ops
}
