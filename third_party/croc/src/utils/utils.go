package utils

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/cespare/xxhash/v2"
	"github.com/kalafut/imohash"
	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
	"github.com/linksocks/linktransfer/third_party/croc/src/mnemonicode"
	"github.com/minio/highwayhash"
	"github.com/schollz/progressbar/v3"
)

const NbPinNumbers = 4
const NbBytesWords = 4

// Get or create home directory
func GetConfigDir(requireValidPath bool) (homedir string, err error) {
	if envHomedir, isSet := os.LookupEnv("CROC_CONFIG_DIR"); isSet {
		homedir = envHomedir
	} else if xdgConfigHome, isSet := os.LookupEnv("XDG_CONFIG_HOME"); isSet {
		homedir = path.Join(xdgConfigHome, "croc")
	} else {
		homedir, err = os.UserHomeDir()
		if err != nil {
			if !requireValidPath {
				err = nil
				homedir = ""
			}
			return
		}
		homedir = path.Join(homedir, ".config", "croc")
	}

	if requireValidPath {
		if _, err = os.Stat(homedir); os.IsNotExist(err) {
			err = os.MkdirAll(homedir, 0o700)
		}
	}
	return
}

// Exists reports whether the named file or directory exists.
func Exists(name string) bool {
	if _, err := os.Stat(name); err != nil {
		if os.IsNotExist(err) {
			return false
		}
	}
	return true
}

// GetInput returns the input with a given prompt
func GetInput(prompt string) string {
	text, _ := ReadInput(prompt)
	return text
}

// ReadInput reads one line without consuming subsequent prompt responses.
func ReadInput(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	var text strings.Builder
	var b [1]byte
	for {
		n, err := os.Stdin.Read(b[:])
		if n > 0 {
			if b[0] == '\n' {
				return strings.TrimSpace(text.String()), nil
			}
			text.WriteByte(b[0])
		}
		if err != nil {
			if errors.Is(err, io.EOF) && text.Len() > 0 {
				return strings.TrimSpace(text.String()), nil
			}
			return strings.TrimSpace(text.String()), err
		}
	}
}

// HashFile returns the hash of a file or, in case of a symlink, the
// SHA256 hash of its target. Takes an argument to specify the algorithm to use.
func HashFile(fname string, algorithm string, showProgress ...bool) (hash256 []byte, err error) {
	doShowProgress := false
	if len(showProgress) > 0 {
		doShowProgress = showProgress[0]
	}
	var fstats os.FileInfo
	fstats, err = os.Lstat(fname)
	if err != nil {
		return nil, err
	}
	if fstats.Mode()&os.ModeSymlink != 0 {
		var target string
		target, err = os.Readlink(fname)
		if err != nil {
			return nil, err
		}
		return []byte(SHA256(target)), nil
	}
	switch algorithm {
	case "imohash":
		return IMOHashFile(fname)
	case "md5":
		return MD5HashFile(fname, doShowProgress)
	case "xxhash":
		return XXHashFile(fname, doShowProgress)
	case "highway":
		return HighwayHashFile(fname, doShowProgress)
	}
	err = fmt.Errorf("unspecified algorithm")
	return
}

// HighwayHashFile returns highwayhash of a file
func HighwayHashFile(fname string, doShowProgress bool) (hashHighway []byte, err error) {
	f, err := os.Open(fname)
	if err != nil {
		return
	}
	defer f.Close()
	key, err := hex.DecodeString("1553c5383fb0b86578c3310da665b4f6e0521acf22eb58a99532ffed02a6b115")
	if err != nil {
		return
	}
	h, err := highwayhash.New(key)
	if err != nil {
		err = fmt.Errorf("could not create highwayhash: %s", err.Error())
		return
	}
	if doShowProgress {
		stat, _ := f.Stat()
		fnameShort := path.Base(fname)
		if len(fnameShort) > 20 {
			fnameShort = fnameShort[:20] + "..."
		}
		bar := progressbar.NewOptions64(stat.Size(),
			progressbar.OptionSetWriter(os.Stderr),
			progressbar.OptionShowBytes(true),
			progressbar.OptionSetDescription(fmt.Sprintf("Hashing %s", fnameShort)),
			progressbar.OptionClearOnFinish(),
			progressbar.OptionFullWidth(),
		)
		if _, err = io.Copy(io.MultiWriter(h, bar), f); err != nil {
			return
		}
	} else {
		if _, err = io.Copy(h, f); err != nil {
			return
		}
	}

	hashHighway = h.Sum(nil)
	return
}

// MD5HashFile returns MD5 hash
func MD5HashFile(fname string, doShowProgress bool) (hash256 []byte, err error) {
	f, err := os.Open(fname)
	if err != nil {
		return
	}
	defer f.Close()

	h := md5.New()
	if doShowProgress {
		stat, _ := f.Stat()
		fnameShort := path.Base(fname)
		if len(fnameShort) > 20 {
			fnameShort = fnameShort[:20] + "..."
		}
		bar := progressbar.NewOptions64(stat.Size(),
			progressbar.OptionSetWriter(os.Stderr),
			progressbar.OptionShowBytes(true),
			progressbar.OptionSetDescription(fmt.Sprintf("Hashing %s", fnameShort)),
			progressbar.OptionClearOnFinish(),
			progressbar.OptionFullWidth(),
		)
		if _, err = io.Copy(io.MultiWriter(h, bar), f); err != nil {
			return
		}
	} else {
		if _, err = io.Copy(h, f); err != nil {
			return
		}
	}

	hash256 = h.Sum(nil)
	return
}

var imofull = imohash.NewCustom(0, 0)
var imopartial = imohash.NewCustom(16*16*8*1024, 128*1024)

// IMOHashFile returns imohash
func IMOHashFile(fname string) (hash []byte, err error) {
	b, err := imopartial.SumFile(fname)
	hash = b[:]
	return
}

// IMOHashFileFull returns imohash of full file
func IMOHashFileFull(fname string) (hash []byte, err error) {
	b, err := imofull.SumFile(fname)
	hash = b[:]
	return
}

// XXHashFile returns the xxhash of a file
func XXHashFile(fname string, doShowProgress bool) (hash256 []byte, err error) {
	f, err := os.Open(fname)
	if err != nil {
		return
	}
	defer f.Close()

	h := xxhash.New()
	if doShowProgress {
		stat, _ := f.Stat()
		fnameShort := path.Base(fname)
		if len(fnameShort) > 20 {
			fnameShort = fnameShort[:20] + "..."
		}
		bar := progressbar.NewOptions64(stat.Size(),
			progressbar.OptionSetWriter(os.Stderr),
			progressbar.OptionShowBytes(true),
			progressbar.OptionSetDescription(fmt.Sprintf("Hashing %s", fnameShort)),
			progressbar.OptionClearOnFinish(),
			progressbar.OptionFullWidth(),
		)
		if _, err = io.Copy(io.MultiWriter(h, bar), f); err != nil {
			return
		}
	} else {
		if _, err = io.Copy(h, f); err != nil {
			return
		}
	}

	hash256 = h.Sum(nil)
	return
}

// SHA256 returns sha256 sum
func SHA256(s string) string {
	sha := sha256.New()
	sha.Write([]byte(s))
	return hex.EncodeToString(sha.Sum(nil))
}

// PublicIP returns public ip address
func PublicIP() (ip string, err error) {
	// ask ipv4.icanhazip.com for the public ip
	// by making http request
	// if the request fails, return nothing
	resp, err := http.Get("http://ipv4.icanhazip.com")
	if err != nil {
		return
	}
	defer resp.Body.Close()

	// read the body of the response
	// and return the ip address
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	ip = strings.TrimSpace(buf.String())

	return
}

// LocalIP returns local ip address
func LocalIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		log.Error(err)
		return ""
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)

	return localAddr.IP.String()
}

// GenerateRandomPin returns a randomly generated pin with set length
func GenerateRandomPin() string {
	s := ""
	max := new(big.Int)
	max.SetInt64(9)
	for range NbPinNumbers {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err)
		}
		s += fmt.Sprintf("%d", v)
	}
	return s
}

// GetRandomName returns mnemonicoded random name
func GetRandomName() string {
	var result []string
	bs := make([]byte, NbBytesWords)
	rand.Read(bs)
	result = mnemonicode.EncodeWordList(result, bs)
	return GenerateRandomPin() + "-" + strings.Join(result, "-")
}

// ByteCountDecimal converts bytes to human readable byte string
func ByteCountDecimal(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "kMGTPE"[exp])
}

// MissingChunks returns the positions of missing chunks.
// If the file doesn't exist or its size differs from fsize, it returns an empty chunk list.
func MissingChunks(fname string, fsize int64, chunkSize int) (chunkRanges []int64) {
	if fsize < 0 || chunkSize <= 0 {
		return nil
	}
	f, err := os.Open(fname)
	if err != nil {
		return nil
	}
	defer f.Close()

	fstat, err := f.Stat()
	if err != nil || fstat.Size() != fsize {
		return nil
	}

	var bar *progressbar.ProgressBar
	showProgress := fsize > 10*1024*1024
	if showProgress {
		fnameShort := path.Base(fname)
		if len(fnameShort) > 20 {
			fnameShort = fnameShort[:20] + "..."
		}
		bar = progressbar.NewOptions64(fsize,
			progressbar.OptionSetWriter(os.Stderr),
			progressbar.OptionShowBytes(true),
			progressbar.OptionSetDescription(fmt.Sprintf("Checking %s", fnameShort)),
			progressbar.OptionClearOnFinish(),
			progressbar.OptionFullWidth(),
			progressbar.OptionThrottle(100*time.Millisecond),
		)
	}

	buffer := make([]byte, chunkSize)
	zeroBuffer := make([]byte, chunkSize)
	zeroOffsets := make([]int64, 0)
	for offset := int64(0); offset < fsize; offset += int64(chunkSize) {
		length := chunkSize
		if remaining := fsize - offset; remaining < int64(length) {
			length = int(remaining)
		}
		n, readErr := f.ReadAt(buffer[:length], offset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			if bar != nil {
				bar.Finish()
			}
			return nil
		}
		if n != length {
			if bar != nil {
				bar.Finish()
			}
			return nil
		}
		if bytes.Equal(buffer[:length], zeroBuffer[:length]) {
			zeroOffsets = append(zeroOffsets, offset)
		}
		if bar != nil {
			bar.Add(n)
		}
	}
	if bar != nil {
		bar.Finish()
	}

	if len(zeroOffsets) == 0 {
		return []int64{}
	}

	chunkRanges = []int64{int64(chunkSize), zeroOffsets[0]}
	runCount := int64(1)
	for i := 1; i < len(zeroOffsets); i++ {
		if zeroOffsets[i] == zeroOffsets[i-1]+int64(chunkSize) {
			runCount++
			continue
		}
		chunkRanges = append(chunkRanges, runCount, zeroOffsets[i])
		runCount = 1
	}
	chunkRanges = append(chunkRanges, runCount)
	return chunkRanges
}

// ChunkRangesToChunks converts chunk ranges to list
func ChunkRangesToChunks(chunkRanges []int64) (chunks []int64) {
	if len(chunkRanges) == 0 {
		return
	}
	chunkSize := chunkRanges[0]
	chunks = []int64{}
	for i := 1; i < len(chunkRanges); i += 2 {
		for j := int64(0); j < (chunkRanges[i+1]); j++ {
			chunks = append(chunks, chunkRanges[i]+j*chunkSize)
		}
	}
	return
}

// GetLocalIPs returns all local ips
func GetLocalIPs() (ips []string, err error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		if ip := LocalIP(); ip != "" {
			return []string{ip}, nil
		}
		return
	}
	ips = []string{}
	for _, address := range addrs {
		// check the address type and if it is not a loopback the display it
		if ipnet, ok := address.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
			if ipnet.IP.To4() != nil {
				ips = append(ips, ipnet.IP.String())
			}
		}
	}
	return
}

func RandomFileName() (fname string, err error) {
	f, err := os.CreateTemp(".", "croc-stdin-")
	if err != nil {
		return
	}
	fname = f.Name()
	_ = f.Close()
	return
}

func FindOpenPorts(host string, portNumStart, numPorts int) (openPorts []int) {
	openPorts = []int{}
	for port := portNumStart; port-portNumStart < 200; port++ {
		timeout := 100 * time.Millisecond
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), timeout)
		if conn != nil {
			conn.Close()
		} else if err != nil {
			openPorts = append(openPorts, port)
		}
		if len(openPorts) >= numPorts {
			return
		}
	}
	return
}

// local ip determination
// https://stackoverflow.com/questions/41240761/check-if-ip-address-is-in-private-network-space
var privateIPBlocks []*net.IPNet

func init() {
	for _, cidr := range []string{
		"127.0.0.0/8",    // IPv4 loopback
		"10.0.0.0/8",     // RFC1918
		"172.16.0.0/12",  // RFC1918
		"192.168.0.0/16", // RFC1918
		"169.254.0.0/16", // RFC3927 link-local
		"::1/128",        // IPv6 loopback
		"fe80::/10",      // IPv6 link-local
		"fc00::/7",       // IPv6 unique local addr
	} {
		_, block, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(fmt.Errorf("parse error on %q: %v", cidr, err))
		}
		privateIPBlocks = append(privateIPBlocks, block)
	}
}

func IsLocalIP(ipaddress string) bool {
	if strings.Contains(ipaddress, "127.0.0.1") {
		return true
	}
	host, _, _ := net.SplitHostPort(ipaddress)
	ip := net.ParseIP(host)
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	for _, block := range privateIPBlocks {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

func ZipDirectory(destination, source string) error {
	archiveRoot := strings.TrimSuffix(filepath.Base(destination), ".zip")
	return ZipDirectoryFiltered(destination, source, archiveRoot, nil)
}

func ZipDirectoryFiltered(destination, source, archiveRoot string, shouldSkip func(string, os.FileInfo) bool) error {
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("failed to create zip file: %w", err)
	}
	return ZipDirectoryToFile(file, source, archiveRoot, shouldSkip)
}

func ZipDirectoryToFile(file *os.File, source, archiveRoot string, shouldSkip func(string, os.FileInfo) bool) (err error) {
	if file == nil {
		return fmt.Errorf("zip destination file is nil")
	}
	destination := file.Name()
	defer func() {
		err = errors.Join(err, file.Close())
		if err != nil {
			_ = os.Remove(destination)
		}
	}()

	if err := file.Truncate(0); err != nil {
		return fmt.Errorf("truncate zip file: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek zip file: %w", err)
	}
	destinationAbs, err := filepath.Abs(destination)
	if err != nil {
		return fmt.Errorf("resolve zip destination: %w", err)
	}

	rootInfo, err := os.Lstat(source)
	if err != nil {
		return fmt.Errorf("inspect source directory: %w", err)
	}
	if !rootInfo.IsDir() {
		return fmt.Errorf("source is not a directory: %s", source)
	}
	if err := ValidFileName(archiveRoot); err != nil {
		return fmt.Errorf("invalid archive root %q: %w", archiveRoot, err)
	}
	if HasPathComponent(archiveRoot, ".ssh") {
		return fmt.Errorf("archive root %q contains a restricted .ssh directory", archiveRoot)
	}

	fmt.Fprintf(os.Stderr, "Zipping %s to %s\n", source, destination)
	writer := zip.NewWriter(file)
	defer func() {
		err = errors.Join(err, writer.Close())
	}()
	writer.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.NoCompression)
	})

	rootHeader, err := zip.FileInfoHeader(rootInfo)
	if err != nil {
		return fmt.Errorf("create archive root header: %w", err)
	}
	rootHeader.Name = filepath.ToSlash(archiveRoot) + "/"
	rootHeader.Method = zip.Store
	rootHeader.Modified = rootInfo.ModTime()
	if _, err := writer.CreateHeader(rootHeader); err != nil {
		return fmt.Errorf("write archive root: %w", err)
	}

	err = filepath.Walk(source, func(pathName string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if pathName == source {
			return nil
		}
		absolutePath, err := filepath.Abs(pathName)
		if err != nil {
			return err
		}
		if absolutePath == destinationAbs {
			return nil
		}
		if shouldSkip != nil && shouldSkip(pathName, info) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		relativePath, err := filepath.Rel(source, pathName)
		if err != nil {
			return err
		}
		archivePath := filepath.ToSlash(filepath.Join(archiveRoot, relativePath))
		if HasParentPathComponent(archivePath) || HasPathComponent(archivePath, ".ssh") {
			return fmt.Errorf("restricted archive path: %q", archivePath)
		}
		if err := ValidFileName(archivePath); err != nil {
			return fmt.Errorf("invalid archive path %q: %w", archivePath, err)
		}

		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return fmt.Errorf("create archive header for %s: %w", pathName, err)
		}
		header.SetModTime(info.ModTime())
		if info.IsDir() {
			header.Name = archivePath + "/"
			header.Method = zip.Store
			if _, err := writer.CreateHeader(header); err != nil {
				return fmt.Errorf("write archive directory %s: %w", archivePath, err)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type in zip source: %s", pathName)
		}

		header.Name = archivePath
		header.Method = zip.Deflate
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return fmt.Errorf("create archive entry for %s: %w", pathName, err)
		}
		sourceFile, err := os.Open(pathName)
		if err != nil {
			return fmt.Errorf("open source file %s: %w", pathName, err)
		}
		written, copyErr := io.Copy(entry, sourceFile)
		closeErr := sourceFile.Close()
		if copyErr != nil {
			return errors.Join(fmt.Errorf("copy %s into archive: %w", pathName, copyErr), closeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close source file %s: %w", pathName, closeErr)
		}
		if written != info.Size() {
			return fmt.Errorf("source file changed while archiving: %s", pathName)
		}
		fmt.Fprintf(os.Stderr, "\r\033[2K")
		fmt.Fprintf(os.Stderr, "\rAdding %s", archivePath)
		return nil
	})
	if err != nil {
		return fmt.Errorf("error during directory walk: %w", err)
	}
	fmt.Fprintf(os.Stderr, "\n")
	return nil
}
func UnzipDirectory(destination string, source string, overwrite ...bool) error {
	return UnzipDirectoryWithOutput(destination, source, os.Stderr, overwrite...)
}

func UnzipDirectoryWithOutput(destination, source string, output io.Writer, overwrite ...bool) error {
	overwriteExisting := len(overwrite) > 0 && overwrite[0]
	if err := os.MkdirAll(destination, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create extraction directory: %w", err)
	}
	root, err := os.OpenRoot(destination)
	if err != nil {
		return fmt.Errorf("failed to open extraction directory: %w", err)
	}
	defer root.Close()
	archive, err := zip.OpenReader(source)
	if err != nil {
		log.Error(err)
		return fmt.Errorf("failed to open zip file: %w", err)
	}
	defer archive.Close()

	entryPaths := make([]string, len(archive.File))
	for i, file := range archive.File {
		entryPath := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(file.Name, "\\", "/")))
		if HasParentPathComponent(file.Name) || !filepath.IsLocal(entryPath) || (entryPath == "." && !file.FileInfo().IsDir()) {
			return fmt.Errorf("invalid archive path %q", file.Name)
		}
		if err := ValidFileName(entryPath); err != nil {
			return fmt.Errorf("invalid archive path %q: %w", file.Name, err)
		}
		if HasPathComponent(entryPath, ".ssh") {
			return fmt.Errorf("archive path %q contains a restricted .ssh directory", file.Name)
		}
		if !file.FileInfo().IsDir() && !file.Mode().IsRegular() {
			return fmt.Errorf("unsupported archive entry type for %q", file.Name)
		}
		entryPaths[i] = entryPath
	}

	modTimes := make(map[string]time.Time)
	var extractionErrors []error
	for i, file := range archive.File {
		entryPath := entryPaths[i]
		fmt.Fprintf(output, "\r\033[2K")
		fmt.Fprintf(output, "\rUnzipping file %s", filepath.Join(destination, entryPath))

		modifiedTime := file.Modified
		if modifiedTime.IsZero() {
			modifiedTime = file.FileHeader.Modified
		}
		if file.FileInfo().IsDir() {
			if err := root.MkdirAll(entryPath, os.ModePerm); err != nil {
				extractionErrors = append(extractionErrors, fmt.Errorf("create directory %s: %w", entryPath, err))
				continue
			}
			if !modifiedTime.IsZero() {
				modTimes[entryPath] = modifiedTime
			}
			continue
		}

		parent := filepath.Dir(entryPath)
		if parent != "." {
			if err := root.MkdirAll(parent, os.ModePerm); err != nil {
				extractionErrors = append(extractionErrors, fmt.Errorf("create directory %s: %w", parent, err))
				continue
			}
		}

		if _, err := root.Lstat(entryPath); err == nil {
			if !overwriteExisting {
				prompt := fmt.Sprintf("\nOverwrite '%s'? (y/N) ", filepath.Join(destination, entryPath))
				choice := strings.ToLower(GetInput(prompt))
				if choice != "y" && choice != "yes" {
					fmt.Fprintf(output, "Skipping '%s'\n", filepath.Join(destination, entryPath))
					continue
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			extractionErrors = append(extractionErrors, fmt.Errorf("inspect path %s: %w", entryPath, err))
			continue
		}

		var suffix [16]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			extractionErrors = append(extractionErrors, fmt.Errorf("create temporary name: %w", err))
			continue
		}
		tempPath := filepath.Join(parent, ".lt-extract-"+hex.EncodeToString(suffix[:]))
		dstFile, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, file.Mode().Perm())
		if err != nil {
			extractionErrors = append(extractionErrors, fmt.Errorf("create file %s: %w", entryPath, err))
			continue
		}
		fileInArchive, err := file.Open()
		if err != nil {
			closeErr := dstFile.Close()
			removeErr := removeIncompleteArchiveFile(root, tempPath)
			extractionErrors = append(extractionErrors, errors.Join(
				fmt.Errorf("open archive entry %s: %w", entryPath, err),
				wrapArchiveEntryError("close file", entryPath, closeErr),
				wrapArchiveEntryError("remove incomplete file", entryPath, removeErr),
			))
			continue
		}
		_, copyErr := io.Copy(dstFile, fileInArchive)
		closeErr := dstFile.Close()
		archiveCloseErr := fileInArchive.Close()
		if copyErr != nil || closeErr != nil || archiveCloseErr != nil {
			removeErr := removeIncompleteArchiveFile(root, tempPath)
			extractionErrors = append(extractionErrors, errors.Join(
				wrapArchiveEntryError("write file", entryPath, copyErr),
				wrapArchiveEntryError("close file", entryPath, closeErr),
				wrapArchiveEntryError("close archive entry", entryPath, archiveCloseErr),
				wrapArchiveEntryError("remove incomplete file", entryPath, removeErr),
			))
			continue
		}
		if !modifiedTime.IsZero() {
			if err := root.Chtimes(tempPath, modifiedTime, modifiedTime); err != nil {
				extractionErrors = append(extractionErrors, errors.Join(fmt.Errorf("set modification time for %s: %w", entryPath, err), removeIncompleteArchiveFile(root, tempPath)))
				continue
			}
		}
		if err := root.Rename(tempPath, entryPath); err != nil {
			extractionErrors = append(extractionErrors, errors.Join(fmt.Errorf("replace file %s: %w", entryPath, err), removeIncompleteArchiveFile(root, tempPath)))
			continue
		}
	}

	for entryPath, modTime := range modTimes {
		if err := root.Chtimes(entryPath, modTime, modTime); err != nil {
			extractionErrors = append(extractionErrors, fmt.Errorf("set modification time for %s: %w", entryPath, err))
		}
	}

	fmt.Fprintf(output, "\n")
	return errors.Join(extractionErrors...)
}

func removeIncompleteArchiveFile(root *os.Root, path string) error {
	if err := root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func wrapArchiveEntryError(operation, path string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s %s: %w", operation, path, err)
}

func HasPathComponent(name, target string) bool {
	normalized := strings.ReplaceAll(name, "\\", "/")
	for _, component := range strings.Split(normalized, "/") {
		if strings.EqualFold(component, target) {
			return true
		}
	}
	return false
}

func HasParentPathComponent(name string) bool {
	normalized := strings.ReplaceAll(name, "\\", "/")
	for _, component := range strings.Split(normalized, "/") {
		if component == ".." {
			return true
		}
	}
	return false
}

// ValidFileName checks path components for characters and names that cannot be
// represented safely on supported operating systems.
func ValidFileName(fname string) error {
	normalized := strings.ReplaceAll(fname, "\\", "/")
	localPath := filepath.FromSlash(normalized)
	if filepath.IsAbs(localPath) || !filepath.IsLocal(localPath) || HasParentPathComponent(normalized) {
		return fmt.Errorf("filename must be a local relative path: %q", fname)
	}
	if strings.ContainsAny(normalized, `<>:"|?*`) {
		return fmt.Errorf("filename contains characters unsupported on Windows: %q", fname)
	}
	for _, component := range strings.Split(normalized, "/") {
		if component == "" || component == "." {
			continue
		}
		if strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
			return fmt.Errorf("filename has a trailing dot or space: %q", fname)
		}
		for _, r := range component {
			if !unicode.IsGraphic(r) || !unicode.IsPrint(r) {
				return fmt.Errorf("filename contains a non-printable character: %q", fname)
			}
		}
		stem := strings.ToUpper(strings.TrimRight(strings.SplitN(component, ".", 2)[0], " ."))
		switch stem {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return fmt.Errorf("filename is reserved on Windows: %q", fname)
		}
		if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return fmt.Errorf("filename is reserved on Windows: %q", fname)
		}
	}
	return nil
}

const crocRemovalFile = "croc-marked-files.txt"

func MarkFileForRemoval(fname string) {
	// append the fname to the list of files to remove
	f, err := os.OpenFile(crocRemovalFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Debug(err)
		return
	}
	defer f.Close()
	_, err = f.WriteString(fname + "\n")
}

func RemoveMarkedFiles() (err error) {
	// read the file and remove all the files
	f, err := os.Open(crocRemovalFile)
	if err != nil {
		return
	}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fname := scanner.Text()
		err = os.Remove(fname)
		if err == nil {
			log.Tracef("Removed %s", fname)
		}
	}
	f.Close()
	os.Remove(crocRemovalFile)
	return
}
