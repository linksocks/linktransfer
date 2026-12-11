package utils

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"context"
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
	"sort"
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
	host, _, err := net.SplitHostPort(ipaddress)
	if err != nil {
		host = strings.Trim(ipaddress, "[]")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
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

func ZipDirectoryToFile(file *os.File, source, archiveRoot string, shouldSkip func(string, os.FileInfo) bool) error {
	return ZipDirectoryToFileWithOutput(file, source, archiveRoot, shouldSkip, os.Stderr)
}

func ZipDirectoryToFileWithOutput(file *os.File, source, archiveRoot string, shouldSkip func(string, os.FileInfo) bool, output io.Writer) error {
	return ZipDirectoryToFileWithContext(context.Background(), file, source, archiveRoot, shouldSkip, output)
}

func hashOpenFile(ctx context.Context, file *os.File) ([]byte, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, contextReader{ctx: ctx, Reader: file}); err != nil {
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return hash.Sum(nil), nil
}

func ZipDirectoryToFileWithContext(ctx context.Context, file *os.File, source, archiveRoot string, shouldSkip func(string, os.FileInfo) bool, output io.Writer) (err error) {
	if file == nil {
		return fmt.Errorf("zip destination file is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if output == nil {
		output = io.Discard
	}
	sourceAbs, err := filepath.Abs(source)
	if err != nil {
		return fmt.Errorf("resolve source directory: %w", err)
	}
	if IsInternalTransferArtifactPath(sourceAbs) {
		return fmt.Errorf("source path is an internal transfer artifact: %q", source)
	}
	destination := file.Name()
	destinationInfo, err := file.Stat()
	if err != nil {
		return errors.Join(fmt.Errorf("inspect zip destination: %w", err), file.Close())
	}
	defer func() {
		err = errors.Join(err, file.Close())
		if err == nil {
			return
		}
		absolute, absErr := filepath.Abs(destination)
		if absErr != nil {
			err = errors.Join(err, absErr)
			return
		}
		parentRoot, openErr := os.OpenRoot(filepath.Dir(absolute))
		if openErr != nil {
			err = errors.Join(err, openErr)
			return
		}
		name := filepath.Base(absolute)
		current, statErr := parentRoot.Lstat(name)
		if statErr == nil && os.SameFile(destinationInfo, current) {
			err = errors.Join(err, parentRoot.Remove(name))
		} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			err = errors.Join(err, statErr)
		}
		err = errors.Join(err, parentRoot.Close())
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := file.Truncate(0); err != nil {
		return fmt.Errorf("truncate zip file: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek zip file: %w", err)
	}

	rootInfo, err := os.Lstat(source)
	if err != nil {
		return fmt.Errorf("inspect source directory: %w", err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("source is not a real directory: %s", source)
	}
	if strings.Contains(filepath.ToSlash(archiveRoot), "\\") {
		return fmt.Errorf("archive root contains a literal backslash: %q", archiveRoot)
	}
	if err := ValidFileName(archiveRoot); err != nil {
		return fmt.Errorf("invalid archive root %q: %w", archiveRoot, err)
	}
	if HasPathComponent(archiveRoot, ".ssh") {
		return fmt.Errorf("archive root %q contains a restricted .ssh directory", archiveRoot)
	}

	sourceRoot, err := os.OpenRoot(source)
	if err != nil {
		return fmt.Errorf("open source directory: %w", err)
	}
	openedRootInfo, err := sourceRoot.Stat(".")
	if err != nil || !SameFileSnapshot(rootInfo, openedRootInfo) {
		return errors.Join(fmt.Errorf("source directory changed while opening: %s", source), err, sourceRoot.Close())
	}
	defer func() {
		err = errors.Join(err, sourceRoot.Close())
	}()

	fmt.Fprintf(output, "Zipping %s to %s\n", source, destination)
	writer := zip.NewWriter(file)
	defer func() {
		err = errors.Join(err, writer.Close())
	}()
	writer.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.NoCompression)
	})

	rootHeader, err := zip.FileInfoHeader(openedRootInfo)
	if err != nil {
		return fmt.Errorf("create archive root header: %w", err)
	}
	rootHeader.Name = filepath.ToSlash(archiveRoot) + "/"
	rootHeader.Method = zip.Store
	rootHeader.Modified = openedRootInfo.ModTime()
	if _, err := writer.CreateHeader(rootHeader); err != nil {
		return fmt.Errorf("write archive root: %w", err)
	}

	if err := zipSourceDirectory(ctx, sourceRoot, source, ".", archiveRoot, openedRootInfo, destinationInfo, shouldSkip, writer, output); err != nil {
		return fmt.Errorf("error during directory walk: %w", err)
	}
	finalRootInfo, statErr := sourceRoot.Stat(".")
	currentRootInfo, pathErr := os.Lstat(source)
	if statErr != nil || pathErr != nil || !SameFileSnapshot(openedRootInfo, finalRootInfo) || !SameFileSnapshot(openedRootInfo, currentRootInfo) {
		return errors.Join(fmt.Errorf("source directory changed while archiving: %s", source), statErr, pathErr)
	}
	fmt.Fprintf(output, "\n")
	return nil
}

func zipSourceDirectory(ctx context.Context, root *os.Root, source, relativeDir, archiveRoot string, expectedDir os.FileInfo, destinationInfo os.FileInfo, shouldSkip func(string, os.FileInfo) bool, writer *zip.Writer, output io.Writer) (retErr error) {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() {
		retErr = errors.Join(retErr, dir.Close())
	}()
	openedDir, err := dir.Stat()
	if err != nil || !SameFileSnapshot(expectedDir, openedDir) {
		return errors.Join(fmt.Errorf("source directory changed while archiving: %s", filepath.Join(source, relativeDir)), err)
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	afterRead, err := dir.Stat()
	if err != nil || !SameFileSnapshot(openedDir, afterRead) {
		return errors.Join(fmt.Errorf("source directory changed while reading: %s", filepath.Join(source, relativeDir)), err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		info, err := root.Lstat(name)
		if err != nil {
			return fmt.Errorf("inspect source entry %s: %w", filepath.Join(source, relativeDir, name), err)
		}
		if IsInternalTransferArtifactName(name) {
			continue
		}
		if os.SameFile(info, destinationInfo) {
			continue
		}
		relativePath := filepath.Join(relativeDir, name)
		pathName := filepath.Join(source, relativePath)
		if shouldSkip != nil && shouldSkip(pathName, info) {
			continue
		}
		current, err := root.Lstat(name)
		if err != nil || !SameFileSnapshot(info, current) {
			return errors.Join(fmt.Errorf("source entry changed during archive selection: %s", pathName), err)
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return fmt.Errorf("unsupported file type in zip source: %s", pathName)
		}

		archivePath := filepath.ToSlash(filepath.Join(archiveRoot, relativePath))
		if strings.Contains(archivePath, "\\") {
			return fmt.Errorf("archive path contains a literal backslash: %q", archivePath)
		}
		if HasParentPathComponent(archivePath) || HasPathComponent(archivePath, ".ssh") {
			return fmt.Errorf("restricted archive path: %q", archivePath)
		}
		if err := ValidFileName(archivePath); err != nil {
			return fmt.Errorf("invalid archive path %q: %w", archivePath, err)
		}
		if err := validateOutputPathLength(filepath.Clean(filepath.FromSlash(archivePath))); err != nil {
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
			childRoot, err := root.OpenRoot(name)
			if err != nil {
				return fmt.Errorf("open source directory %s: %w", pathName, err)
			}
			childInfo, statErr := childRoot.Stat(".")
			if statErr != nil || !SameFileSnapshot(info, childInfo) {
				return errors.Join(fmt.Errorf("source directory changed while opening: %s", pathName), statErr, childRoot.Close())
			}
			if _, err := writer.CreateHeader(header); err != nil {
				return errors.Join(fmt.Errorf("write archive directory %s: %w", archivePath, err), childRoot.Close())
			}
			walkErr := zipSourceDirectory(ctx, childRoot, source, relativePath, archiveRoot, childInfo, destinationInfo, shouldSkip, writer, output)
			finalChildInfo, childStatErr := childRoot.Stat(".")
			currentChildInfo, pathErr := root.Lstat(name)
			closeErr := childRoot.Close()
			if walkErr != nil || childStatErr != nil || pathErr != nil || !SameFileSnapshot(childInfo, finalChildInfo) || !SameFileSnapshot(childInfo, currentChildInfo) {
				return errors.Join(fmt.Errorf("source directory changed while archiving: %s", pathName), walkErr, childStatErr, pathErr, closeErr)
			}
			if closeErr != nil {
				return fmt.Errorf("close source directory %s: %w", pathName, closeErr)
			}
			continue
		}
		if os.SameFile(info, destinationInfo) {
			continue
		}

		header.Name = archivePath
		header.Method = zip.Deflate
		entryWriter, err := writer.CreateHeader(header)
		if err != nil {
			return fmt.Errorf("create archive entry for %s: %w", pathName, err)
		}
		sourceFile, err := root.Open(name)
		if err != nil {
			return fmt.Errorf("open source file %s: %w", pathName, err)
		}
		opened, statErr := sourceFile.Stat()
		if statErr != nil || !SameFileSnapshot(info, opened) {
			return errors.Join(fmt.Errorf("source file changed while archiving: %s", pathName), statErr, sourceFile.Close())
		}
		sourceHash, hashErr := hashOpenFile(ctx, sourceFile)
		if hashErr != nil {
			return errors.Join(fmt.Errorf("hash source file %s: %w", pathName, hashErr), sourceFile.Close())
		}
		confirmedHash, confirmErr := hashOpenFile(ctx, sourceFile)
		if confirmErr != nil || !bytes.Equal(sourceHash, confirmedHash) {
			return errors.Join(fmt.Errorf("source file changed while preparing archive: %s", pathName), confirmErr, sourceFile.Close())
		}
		streamHash := sha256.New()
		written, copyErr := io.Copy(entryWriter, io.TeeReader(contextReader{ctx: ctx, Reader: sourceFile}, streamHash))
		after, afterErr := sourceFile.Stat()
		current, currentErr := root.Lstat(name)
		closeErr := sourceFile.Close()
		if copyErr != nil {
			return errors.Join(fmt.Errorf("copy %s into archive: %w", pathName, copyErr), closeErr)
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(err, closeErr)
		}
		if written != info.Size() || afterErr != nil || currentErr != nil || !SameFileSnapshot(info, after) || !SameFileSnapshot(info, current) || !bytes.Equal(sourceHash, streamHash.Sum(nil)) {
			return errors.Join(fmt.Errorf("source file changed while archiving: %s", pathName), afterErr, currentErr, closeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close source file %s: %w", pathName, closeErr)
		}
		fmt.Fprintf(output, "\r\033[2K")
		fmt.Fprintf(output, "\rAdding %s", archivePath)
	}
	finalDirInfo, err := dir.Stat()
	if err != nil || !SameFileSnapshot(openedDir, finalDirInfo) {
		return errors.Join(fmt.Errorf("source directory changed while archiving: %s", filepath.Join(source, relativeDir)), err)
	}
	return nil
}
func UnzipDirectory(destination string, source string, overwrite ...bool) error {
	return UnzipDirectoryWithOutput(destination, source, os.Stderr, overwrite...)
}

func UnzipDirectoryWithOutput(destination, source string, output io.Writer, overwrite ...bool) error {
	return UnzipDirectoryWithOptions(destination, source, output, len(overwrite) > 0 && overwrite[0], false)
}

func UnzipDirectoryWithOptions(destination, source string, output io.Writer, overwriteExisting, preservePermissions bool) error {
	return UnzipDirectoryWithContext(context.Background(), destination, source, output, overwriteExisting, preservePermissions)
}

func UnzipDirectoryWithContext(ctx context.Context, destination, source string, output io.Writer, overwriteExisting, preservePermissions bool) error {
	return UnzipDirectoryWithReservation(ctx, destination, source, output, overwriteExisting, preservePermissions, nil, nil, nil)
}

func UnzipDirectoryWithReservation(ctx context.Context, destination, source string, output io.Writer, overwriteExisting, preservePermissions bool, reserve func(files, folders []string) error, manifestSinks []map[string][]byte, conflictResolver OutputPathConflictResolver, caseProbes ...CaseSensitivityProbe) error {
	return UnzipDirectoryWithPathConflicts(ctx, destination, source, output, overwriteExisting, preservePermissions, reserve, manifestSinks, conflictResolver, caseProbes...)
}

func UnzipDirectoryWithPathConflicts(ctx context.Context, destination, source string, output io.Writer, overwriteExisting, preservePermissions bool, reserve func(files, folders []string) error, manifestSinks []map[string][]byte, conflictResolver OutputPathConflictResolver, caseProbes ...CaseSensitivityProbe) error {
	return UnzipDirectoryWithPathConflictsAndLimits(ctx, destination, source, output, overwriteExisting, preservePermissions, reserve, manifestSinks, conflictResolver, DefaultArchiveExtractionLimits(), caseProbes...)
}

func UnzipDirectoryWithPathConflictsAndLimits(ctx context.Context, destination, source string, output io.Writer, overwriteExisting, preservePermissions bool, reserve func(files, folders []string) error, manifestSinks []map[string][]byte, conflictResolver OutputPathConflictResolver, limits ArchiveExtractionLimits, caseProbes ...CaseSensitivityProbe) error {
	var caseProbe CaseSensitivityProbe
	if len(caseProbes) > 0 {
		caseProbe = caseProbes[0]
	}
	return unzipDirectoryWithPathConflicts(ctx, destination, source, output, overwriteExisting, preservePermissions, reserve, manifestSinks, conflictResolver, caseProbe, nil, limits, nil, nil)
}

// UnzipDirectoryWithPathConflictsAndLimitsFromRoot extracts an archive through a trusted root after verifying its file identity.
func UnzipDirectoryWithPathConflictsAndLimitsFromRoot(ctx context.Context, destination string, sourceRoot *os.Root, source string, expected os.FileInfo, output io.Writer, overwriteExisting, preservePermissions bool, reserve func(files, folders []string) error, manifestSinks []map[string][]byte, conflictResolver OutputPathConflictResolver, limits ArchiveExtractionLimits, caseProbe CaseSensitivityProbe) error {
	if sourceRoot == nil || expected == nil {
		return fmt.Errorf("archive source root and identity are required")
	}
	return unzipDirectoryWithPathConflicts(ctx, destination, source, output, overwriteExisting, preservePermissions, reserve, manifestSinks, conflictResolver, caseProbe, nil, limits, sourceRoot, expected)
}

func unzipDirectoryWithPathConflicts(ctx context.Context, destination, source string, output io.Writer, overwriteExisting, preservePermissions bool, reserve func(files, folders []string) error, manifestSinks []map[string][]byte, conflictResolver OutputPathConflictResolver, caseProbe CaseSensitivityProbe, normalizationProbe pathNormalizationProbe, limits ArchiveExtractionLimits, sourceRoot *os.Root, expectedSource os.FileInfo) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateArchiveExtractionLimits(limits); err != nil {
		return err
	}
	var archiveFile *os.File
	var err error
	if sourceRoot == nil {
		archiveFile, err = os.Open(source)
	} else {
		if expectedSource == nil {
			return fmt.Errorf("archive source identity is required")
		}
		entryInfo, statErr := sourceRoot.Lstat(source)
		if statErr != nil {
			return fmt.Errorf("inspect rooted zip file: %w", statErr)
		}
		if !entryInfo.Mode().IsRegular() || !SameFileSnapshot(expectedSource, entryInfo) {
			return fmt.Errorf("rooted zip file changed before extraction: %s", source)
		}
		archiveFile, err = sourceRoot.Open(source)
		if err == nil {
			openedInfo, openedErr := archiveFile.Stat()
			if openedErr != nil || !SameFileSnapshot(entryInfo, openedInfo) {
				_ = archiveFile.Close()
				return errors.Join(fmt.Errorf("rooted zip file changed while opening: %s", source), openedErr)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("failed to open zip file: %w", err)
	}
	defer func() {
		retErr = errors.Join(retErr, archiveFile.Close())
	}()
	archiveInfo, err := archiveFile.Stat()
	if err != nil {
		return fmt.Errorf("inspect zip file: %w", err)
	}
	if err := validateArchiveFile(archiveFile, limits); err != nil {
		return err
	}
	archive, err := zip.NewReader(archiveFile, archiveInfo.Size())
	if err != nil {
		log.Error(err)
		return fmt.Errorf("failed to read zip file: %w", err)
	}
	if err := validateArchiveEntrySizes(archive.File, limits); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(destination, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create extraction directory: %w", err)
	}
	root, err := os.OpenRoot(destination)
	if err != nil {
		return fmt.Errorf("failed to open extraction directory: %w", err)
	}
	defer root.Close()
	var tempFiles []*archiveTempFile
	var createdDirs []archiveCreatedDirectory
	rootSnapshot, err := snapshotArchiveDirectory(root, ".")
	if err != nil {
		return fmt.Errorf("snapshot extraction directory: %w", err)
	}
	originalDirSnapshots := map[string]archiveDirectorySnapshot{".": rootSnapshot}
	committed := false
	defer func() {
		for _, tempFile := range tempFiles {
			if tempFile != nil && tempFile.path != "" {
				retErr = errors.Join(retErr, removeIncompleteArchiveFile(root, tempFile.path, tempFile.info, tempFile.hash))
			}
		}
		if !committed {
			if rollbackErr := rollbackArchiveDirectories(root, createdDirs, originalDirSnapshots); rollbackErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("rollback archive directories: %w", rollbackErr))
			}
		}
	}()
	entryPaths := make([]string, len(archive.File))
	filePaths := make([]string, 0, len(archive.File))
	fileEntryIndexes := make([]int, 0, len(archive.File))
	var folderPaths []string
	for i, file := range archive.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		entryPath := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(file.Name, "\\", "/")))
		if HasParentPathComponent(file.Name) || !filepath.IsLocal(entryPath) || (entryPath == "." && !file.FileInfo().IsDir()) {
			return fmt.Errorf("invalid archive path %q", file.Name)
		}
		if err := ValidFileName(entryPath); err != nil {
			return fmt.Errorf("invalid archive path %q: %w", file.Name, err)
		}
		if err := validateOutputPathLength(entryPath); err != nil {
			return fmt.Errorf("invalid archive path %q: %w", file.Name, err)
		}
		if HasPathComponent(entryPath, ".ssh") {
			return fmt.Errorf("archive path %q contains a restricted .ssh directory", file.Name)
		}
		if !file.FileInfo().IsDir() && !file.Mode().IsRegular() {
			return fmt.Errorf("unsupported archive entry type for %q", file.Name)
		}
		entryPaths[i] = entryPath
		if file.FileInfo().IsDir() {
			folderPaths = append(folderPaths, entryPath)
		} else {
			filePaths = append(filePaths, entryPath)
			fileEntryIndexes = append(fileEntryIndexes, i)
		}
	}
	caseResolver := newPathCaseResolverWithProbes(root, caseProbe, normalizationProbe)
	conflicts, err := caseResolver.FindFileConflicts(filePaths)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		if conflictResolver == nil {
			return fmt.Errorf("archive contains paths that collide on a case-insensitive destination")
		}
		renamed, skipped, err := conflictResolver(filePaths, conflicts, caseResolver)
		if err != nil {
			return err
		}
		for fileIndex, entryIndex := range fileEntryIndexes {
			if skipped[fileIndex] {
				entryPaths[entryIndex] = ""
				continue
			}
			if newPath, ok := renamed[fileIndex]; ok {
				newPath = filepath.Clean(newPath)
				if !filepath.IsLocal(newPath) {
					return fmt.Errorf("invalid renamed archive path %q", newPath)
				}
				if err := ValidFileName(newPath); err != nil {
					return fmt.Errorf("invalid renamed archive path %q: %w", newPath, err)
				}
				if err := validateOutputPathLength(newPath); err != nil {
					return fmt.Errorf("invalid renamed archive path %q: %w", newPath, err)
				}
				entryPaths[entryIndex] = newPath
			}
		}
	}

	entryIndexes := make([]int, 0, len(entryPaths))
	entryNames := make([]string, 0, len(entryPaths))
	for i, entryPath := range entryPaths {
		if entryPath == "" && !archive.File[i].FileInfo().IsDir() {
			continue
		}
		entryIndexes = append(entryIndexes, i)
		entryNames = append(entryNames, entryPath)
	}
	mappedNames, err := caseResolver.MapPaths(entryNames)
	if err != nil {
		return err
	}
	for i, entryIndex := range entryIndexes {
		entryPaths[entryIndex] = mappedNames[i]
	}

	filePaths = filePaths[:0]
	folderPaths = folderPaths[:0]
	for i, file := range archive.File {
		entryPath := entryPaths[i]
		if entryPath == "" && !file.FileInfo().IsDir() {
			continue
		}
		if file.FileInfo().IsDir() {
			folderPaths = append(folderPaths, entryPath)
		} else {
			filePaths = append(filePaths, entryPath)
		}
	}
	remaining, err := caseResolver.FindFileConflicts(filePaths)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return fmt.Errorf("archive path conflicts remain after resolution")
	}
	if err := ValidateOutputPaths(filePaths, folderPaths); err != nil {
		return err
	}
	if err := ValidateDestinationPaths(ctx, root, filePaths, folderPaths, false); err != nil {
		return err
	}
	if reserve != nil {
		if err := reserve(filePaths, folderPaths); err != nil {
			return err
		}
	}
	modTimes := make(map[string]time.Time)
	var extractionErrors []error
	var totalBytes int64
	var stagedFiles []stagedArchiveFile
	for i, file := range archive.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		entryPath := entryPaths[i]
		if entryPath == "" && !file.FileInfo().IsDir() {
			continue
		}
		if file.FileInfo().IsDir() {
			if err := ValidateDestinationPaths(ctx, root, nil, []string{entryPath}, false); err != nil {
				return err
			}
		} else if err := ValidateDestinationPaths(ctx, root, []string{entryPath}, nil, false); err != nil {
			return err
		}
		fmt.Fprintf(output, "\r\033[2K")
		fmt.Fprintf(output, "\rUnzipping file %s", filepath.Join(destination, entryPath))

		modifiedTime := file.Modified
		if modifiedTime.IsZero() {
			modifiedTime = file.FileHeader.Modified
		}
		if file.FileInfo().IsDir() {
			if err := mkdirAllArchiveTracked(root, entryPath, &createdDirs, originalDirSnapshots); err != nil {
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
			if err := mkdirAllArchiveTracked(root, parent, &createdDirs, originalDirSnapshots); err != nil {
				extractionErrors = append(extractionErrors, fmt.Errorf("create directory %s: %w", parent, err))
				continue
			}
		}
		existing, inspectErr := root.Lstat(entryPath)
		var existingHash []byte
		if inspectErr == nil && existing.Mode().IsRegular() {
			existingHash, err = HashRootFile(ctx, root, entryPath, existing)
			if err != nil && !errors.Is(err, os.ErrPermission) {
				extractionErrors = append(extractionErrors, fmt.Errorf("hash existing destination %s: %w", entryPath, err))
				continue
			}
			if errors.Is(err, os.ErrPermission) {
				existingHash = nil
			}
		}
		if err := inspectErr; err == nil {
			if err := ValidateExistingFileType(existing); err != nil {
				extractionErrors = append(extractionErrors, fmt.Errorf("inspect path %s: %w", entryPath, err))
				continue
			}
			if !overwriteExisting {
				prompt := fmt.Sprintf("\nOverwrite '%s'? (y/N) ", filepath.Join(destination, entryPath))
				input, inputErr := ReadInputContext(ctx, prompt)
				if err := ctx.Err(); err != nil {
					return err
				}
				choice := strings.ToLower(input)
				if inputErr != nil || (choice != "y" && choice != "yes") {
					fmt.Fprintf(output, "Skipping '%s'\n", filepath.Join(destination, entryPath))
					continue
				}
			}
		} else if !errors.Is(inspectErr, os.ErrNotExist) {
			extractionErrors = append(extractionErrors, fmt.Errorf("inspect path %s: %w", entryPath, inspectErr))
			continue
		}

		var suffix [16]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			extractionErrors = append(extractionErrors, fmt.Errorf("create temporary name: %w", err))
			continue
		}
		tempPath := filepath.Join(parent, ".lt-extract-"+hex.EncodeToString(suffix[:]))
		dstFile, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if err != nil {
			extractionErrors = append(extractionErrors, fmt.Errorf("create file %s: %w", entryPath, err))
			continue
		}
		tempInfo, statErr := dstFile.Stat()
		if statErr != nil {
			closeErr := dstFile.Close()
			extractionErrors = append(extractionErrors, errors.Join(fmt.Errorf("inspect temporary archive file %s; preserved %s", entryPath, tempPath), statErr, closeErr))
			continue
		}
		tempFile := &archiveTempFile{path: tempPath, info: tempInfo}
		tempFiles = append(tempFiles, tempFile)
		fileInArchive, err := file.Open()
		if err != nil {
			closeErr := dstFile.Close()
			emptyHash := sha256.Sum256(nil)
			tempFile.hash = append([]byte(nil), emptyHash[:]...)
			extractionErrors = append(extractionErrors, errors.Join(
				fmt.Errorf("open archive entry %s: %w", entryPath, err),
				wrapArchiveEntryError("close file", entryPath, closeErr),
			))
			continue
		}
		entryHash := sha256.New()
		budget := &archiveBudgetWriter{
			writer:     io.MultiWriter(dstFile, entryHash),
			path:       entryPath,
			limits:     limits,
			totalBytes: &totalBytes,
		}
		_, copyErr := io.Copy(budget, contextReader{ctx: ctx, Reader: fileInArchive})
		closeErr := dstFile.Close()
		archiveCloseErr := fileInArchive.Close()
		entryHashBytes := entryHash.Sum(nil)
		currentTemp, tempStatErr := root.Lstat(tempPath)
		if tempStatErr != nil || !os.SameFile(tempInfo, currentTemp) {
			extractionErrors = append(extractionErrors, errors.Join(fmt.Errorf("temporary archive file changed while extracting; preserved %s", tempPath), tempStatErr, closeErr, archiveCloseErr))
			continue
		}
		tempFile.info = currentTemp
		tempFile.hash = append([]byte(nil), entryHashBytes...)
		if err := ctx.Err(); err != nil {
			return errors.Join(err, closeErr, archiveCloseErr)
		}
		if errors.Is(copyErr, errArchiveEntrySizeLimit) || errors.Is(copyErr, errArchiveTotalSizeLimit) {
			return errors.Join(fmt.Errorf("extract archive entry %s: %w", entryPath, copyErr), closeErr, archiveCloseErr)
		}
		if copyErr == nil && uint64(budget.fileBytes) != file.UncompressedSize64 {
			copyErr = fmt.Errorf("archive entry size mismatch: declared %d bytes, extracted %d bytes", file.UncompressedSize64, budget.fileBytes)
		}
		if copyErr != nil || closeErr != nil || archiveCloseErr != nil {
			extractionErrors = append(extractionErrors, errors.Join(
				wrapArchiveEntryError("write file", entryPath, copyErr),
				wrapArchiveEntryError("close file", entryPath, closeErr),
				wrapArchiveEntryError("close archive entry", entryPath, archiveCloseErr),
			))
			continue
		}
		if !modifiedTime.IsZero() {
			if err := root.Chtimes(tempPath, modifiedTime, modifiedTime); err != nil {
				currentTemp, statErr := root.Lstat(tempPath)
				if statErr == nil && os.SameFile(tempFile.info, currentTemp) {
					tempFile.info = currentTemp
				}
				extractionErrors = append(extractionErrors, errors.Join(fmt.Errorf("set modification time for %s: %w", entryPath, err), statErr))
				continue
			}
			currentTemp, statErr := root.Lstat(tempPath)
			if statErr != nil || !os.SameFile(tempFile.info, currentTemp) {
				extractionErrors = append(extractionErrors, errors.Join(fmt.Errorf("temporary archive file changed after timestamp update; preserved %s", tempPath), statErr))
				continue
			}
			tempFile.info = currentTemp
		}
		stagedFiles = append(stagedFiles, stagedArchiveFile{
			temp:         tempFile,
			entryPath:    entryPath,
			existing:     existing,
			existingHash: existingHash,
			hash:         entryHashBytes,
			mode:         file.Mode().Perm(),
		})
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Fprintf(output, "\n")
	if err := errors.Join(extractionErrors...); err != nil {
		return err
	}
	if err := commitStagedArchiveFiles(ctx, root, stagedFiles, modTimes, preservePermissions, manifestSinks, destination); err != nil {
		return err
	}
	committed = true
	return nil
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func removeIncompleteArchiveFile(root *os.Root, path string, expected os.FileInfo, expectedHash []byte) error {
	if expected == nil {
		return fmt.Errorf("temporary archive file identity is unavailable; preserved %s", path)
	}
	if len(expectedHash) == 0 {
		return fmt.Errorf("temporary archive file content identity is unavailable; preserved %s", path)
	}
	current, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !SameFileSnapshot(expected, current) {
		return fmt.Errorf("temporary archive file changed; preserved %s", path)
	}
	actualHash, hashErr := HashRootFile(context.Background(), root, path, expected)
	if hashErr != nil {
		return fmt.Errorf("verify temporary archive file before cleanup %s: %w", path, hashErr)
	}
	if !bytes.Equal(actualHash, expectedHash) {
		return fmt.Errorf("temporary archive file content changed; preserved %s", path)
	}
	current, err = root.Lstat(path)
	if err != nil || !SameFileSnapshot(expected, current) {
		return errors.Join(fmt.Errorf("temporary archive file changed during cleanup; preserved %s", path), err)
	}
	return root.Remove(path)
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
const TransferReservationPrefix = ".lt-lease-v1-"
const TransferReservationSuffix = ".lock"

func IsTransferReservationName(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, TransferReservationPrefix) && strings.HasSuffix(name, TransferReservationSuffix)
}

func IsInternalTransferArtifactName(name string) bool {
	name = strings.ToLower(name)
	if IsTransferReservationName(name) {
		return true
	}
	for _, prefix := range []string{".lt-archive-", ".lt-stdout-", ".lt-extract-", ".lt-lease-v1-dir-", ".lt-case-probe-", ".lt-normalization-probe-"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func IsInternalTransferArtifactPath(name string) bool {
	normalized := filepath.ToSlash(filepath.Clean(name))
	for _, component := range strings.Split(normalized, "/") {
		if IsInternalTransferArtifactName(component) {
			return true
		}
	}
	return false
}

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
		if IsInternalTransferArtifactName(component) {
			return fmt.Errorf("filename uses a reserved transfer name: %q", fname)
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
