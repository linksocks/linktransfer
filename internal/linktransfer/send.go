package linktransfer

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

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
			if cmd.Flags().Changed("text") && len(args) > 0 {
				return fmt.Errorf("cannot combine --text with file or directory paths")
			}
			if len(args) == 0 && text == "" {
				return fmt.Errorf("must specify at least one path, or use --text")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) (runErr error) {
			status := func(format string, args ...any) {
				if !quiet {
					fmt.Fprintf(os.Stderr, format, args...)
				}
			}
			if err := validateThreadCount(tunnel.Threads); err != nil {
				return err
			}
			if code == "" {
				generatedCode, codeErr := getRandomCode()
				if codeErr != nil {
					return codeErr
				}
				code = generatedCode
			}
			fnames := make([]string, 0, len(args)+1)
			for _, a := range args {
				fnames = append(fnames, filepath.Clean(a))
			}
			if text != "" {
				fname, tempInfo, tempHash, err := writeTempTextFile(text)
				if err != nil {
					return err
				}
				defer func() {
					runErr = errors.Join(runErr, removeTempFileIfSame(fname, tempInfo, tempHash))
				}()
				fnames = append(fnames, fname)
			}

			ops := buildSendOptions(code, text, zipFolder, noCompress, gitIgnore, yes, ask, quiet, exclude, throttleUpload)

			var archiveOutput io.Writer = os.Stderr
			if quiet {
				archiveOutput = io.Discard
			}
			filesInfo, emptyFolders, totalFolders, err := croc.GetFilesInfoWithContext(ctx, fnames, ops.ZipFolder, ops.GitIgnore, ops.Exclude, archiveOutput, "")
			if err != nil {
				return err
			}
			defer func() {
				for _, file := range filesInfo {
					if file.TempFile {
						runErr = errors.Join(runErr, croc.RemoveTemporaryFile(file))
					}
				}
			}()

			if len(filesInfo) == 0 && len(emptyFolders) == 0 {
				return fmt.Errorf("no files or directories to send after filtering")
			}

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

			recvCommands := receiverCommands(code, tunnel)
			recvHint := formatReceiverCommands(recvCommands)
			writeSendInstructions(os.Stderr, recvCommands)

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
				receiverPresent := trt.partnerCount != nil && trt.partnerCount() > 0
				receiverDisconnect := watchPeerDisconnect(attemptCtx, trt, "receiver", receiverPresent)
				go func() {
					done <- client.Send(filesInfo, emptyFolders, totalFolders)
				}()

				select {
				case sendErr = <-done:
				case peerErr := <-receiverDisconnect:
					sendErr = waitForTransferAfterPeerDisconnect(done, peerErr, cancelAttempt)
				case <-relay.failed:
					return errors.Join(fmt.Errorf("local relay stopped: %w", relay.failureError()), cancelAndWaitForTransfer(done, cancelAttempt))
				case <-ctx.Done():
					return errors.Join(ctx.Err(), cancelAndWaitForTransfer(done, cancelAttempt))
				}
				cancelAttempt()

				if sendErr == nil {
					writeTransferComplete(os.Stderr)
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
	cmd.Flags().BoolVar(&yes, "yes", false, "Automatically agree to local prompts")
	cmd.Flags().BoolVar(&ask, "ask", false, "Confirm the receiver machine before sending")
	cmd.Flags().BoolVar(&quiet, "quiet", false, "Suppress progress output (confirmation prompts remain visible)")
	addTunnelFlags(cmd, &tunnel)

	return cmd
}

// recvCommand renders the POSIX receiver command for compatibility with existing callers.
func recvCommand(code string, t tunnelOptions) string {
	return renderReceiverCommand(receiverCommandArgs(code, t), receiverShellPOSIX)
}

type receiverShell string

const (
	receiverShellPOSIX      receiverShell = "posix"
	receiverShellPowerShell receiverShell = "powershell"
	receiverShellCMD        receiverShell = "cmd"
)

type receiverCommand struct {
	label   string
	command string
}

func receiverCommandArgs(code string, t tunnelOptions) []string {
	args := []string{"lt", "recv"}
	if strings.HasPrefix(code, "-") || strings.TrimSpace(code) != code {
		args = append(args, "--code")
	}
	args = append(args, code)
	if t.URL != defaultWSURL {
		args = append(args, "--url", t.URL)
	}
	if t.Threads != defaultThreads {
		args = append(args, "--threads", strconv.Itoa(t.Threads))
	}
	if t.DirectMode != "" && t.DirectMode != string(linksocks.DirectModeAuto) {
		args = append(args, "--direct-mode", t.DirectMode)
	}
	return args
}

func receiverCommands(code string, t tunnelOptions) []receiverCommand {
	args := receiverCommandArgs(code, t)
	return []receiverCommand{
		{label: "POSIX (sh/bash)", command: renderReceiverCommand(args, receiverShellPOSIX)},
		{label: "PowerShell", command: renderReceiverCommand(args, receiverShellPowerShell)},
		{label: "Command Prompt (CMD; uses PowerShell)", command: renderReceiverCommand(args, receiverShellCMD)},
	}
}

func formatReceiverCommands(commands []receiverCommand) string {
	var output strings.Builder
	for _, command := range commands {
		fmt.Fprintf(&output, "%s:\n  %s\n", command.label, command.command)
	}
	return output.String()
}

func renderReceiverCommand(args []string, shell receiverShell) string {
	quoted := make([]string, len(args))
	switch shell {
	case receiverShellPowerShell:
		for i, arg := range args {
			quoted[i] = quotePowerShellArg(arg)
		}
		return "& " + strings.Join(quoted, " ")
	case receiverShellCMD:
		return renderCMDCommand(args)
	default:
		return renderPOSIXReceiverCommand(args)
	}
}

func renderPOSIXReceiverCommand(args []string) string {
	if len(args) < 3 {
		return strings.Join(args, " ")
	}
	parts := []string{args[0], args[1]}
	index := 2
	if args[index] == "--code" && index+1 < len(args) {
		parts = append(parts, args[index], quoteShellArg(args[index+1]))
		index += 2
	} else {
		parts = append(parts, quoteShellArg(args[index]))
		index++
	}
	for index < len(args) {
		flag := args[index]
		index++
		if index >= len(args) {
			parts = append(parts, quoteShellArg(flag))
			break
		}
		value := args[index]
		index++
		if flag == "--threads" || flag == "--direct-mode" {
			parts = append(parts, flag, value)
		} else {
			parts = append(parts, flag, quoteShellArg(value))
		}
	}
	return strings.Join(parts, " ")
}

func quotePowerShellArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func renderCMDCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = quotePowerShellArg(arg)
	}
	script := "$ErrorActionPreference = 'Stop'\n& " + strings.Join(quoted, " ") + "\nexit $LASTEXITCODE"
	units := utf16.Encode([]rune(script))
	encoded := make([]byte, len(units)*2)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(encoded[i*2:], unit)
	}
	return "powershell.exe -NoLogo -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(encoded)
}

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
