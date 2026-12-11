package croc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/denisbrodbeck/machineid"
	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
	"github.com/schollz/pake/v3"
	"github.com/schollz/peerdiscovery"
	"github.com/schollz/progressbar/v3"
	"github.com/skip2/go-qrcode"
	"golang.org/x/term"
	"golang.org/x/time/rate"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/compress"
	"github.com/linksocks/linktransfer/third_party/croc/src/crypt"
	"github.com/linksocks/linktransfer/third_party/croc/src/message"
	"github.com/linksocks/linktransfer/third_party/croc/src/models"
	"github.com/linksocks/linktransfer/third_party/croc/src/tcp"
	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

var (
	ipRequest        = []byte("ips?")
	handshakeRequest = []byte("handshake")
)

func init() {
	log.SetLevel("debug")
}

// Debug toggles debug mode
func Debug(debug bool) {
	if debug {
		log.SetLevel("debug")
	} else {
		log.SetLevel("warn")
	}
}

// Options specifies user specific options
type Options struct {
	IsSender             bool
	SharedSecret         string
	RoomName             string
	Debug                bool
	RelayAddress         string
	RelayAddress6        string
	RelayPorts           []string
	RelayPassword        string
	Stdout               bool
	NoPrompt             bool
	NoMultiplexing       bool
	DisableLocal         bool
	OnlyLocal            bool
	IgnoreStdin          bool
	Ask                  bool
	SendingText          bool
	NoCompress           bool
	IP                   string
	Overwrite            bool
	PreservePermissions  bool
	MaxArchiveFileBytes  int64
	MaxArchiveTotalBytes int64
	MaxArchiveBytes      int64
	MaxArchiveEntries    int
	AutoResume           bool
	ResumeState          *ResumeState
	Curve                string
	HashAlgorithm        string
	ThrottleUpload       string
	ZipFolder            bool
	TestFlag             bool
	GitIgnore            bool
	MulticastAddress     string
	ShowQrCode           bool
	Exclude              []string
	Quiet                bool
	DisableClipboard     bool
	ExtendedClipboard    bool
	DisplayName          string
	SilenceInstructions  bool
}

type SimpleMessage struct {
	Bytes []byte
	Kind  string
}

// Client holds the state of the croc transfer
type Client struct {
	Options                         Options
	Pake                            *pake.Pake
	Key                             []byte
	ExternalIP, ExternalIPConnected string

	// steps involved in forming relationship
	Step1ChannelSecured       bool
	Step2FileInfoTransferred  bool
	Step3RecipientRequestFile bool
	Step4FileTransferred      bool
	Step5CloseChannels        bool
	SuccessfulTransfer        bool

	// send / receive information of all files
	FilesToTransfer           []FileInfo
	EmptyFoldersToTransfer    []FileInfo
	TotalNumberOfContents     int
	TotalNumberFolders        int
	FilesToTransferCurrentNum int
	FilesHasFinished          map[int]struct{}
	finishedSnapshots         map[int]os.FileInfo
	conflictSkipped           map[int]struct{}
	TotalFilesIgnored         int

	// send / receive information of current file
	CurrentFile            *os.File
	CurrentFileChunkRanges []int64
	CurrentFileIsClosed    bool
	LastFolder             string

	TotalSent              int64
	TotalChunksTransferred int
	receivedChunks         map[int64]struct{}
	receiveExpected        int64
	sendWG                 sync.WaitGroup
	receiveWG              sync.WaitGroup
	limiter                *rate.Limiter

	// tcp connections
	conn []*comm.Comm

	bar             *progressbar.ProgressBar
	longestFilename int
	firstSend       bool

	mutex                    *sync.Mutex
	controlMu                *sync.Mutex // serializes writes on the control channel (conn[0])
	transferErr              error
	fileOps                  receiverFileOperations
	progressPending          int64
	progressFlush            chan chan struct{}
	progressOnce             sync.Once
	fread                    *os.File
	numfinished              int
	quit                     chan bool
	finishedNum              int
	numberOfTransferredFiles int

	// recipientFinishedLocally tracks completion of the receiver's payload before
	// waiting for the sender's final acknowledgement.
	recipientFinishedLocally bool
	senderApproved           bool
	senderApprovedMachineID  string
	awaitingSenderApproval   bool
	approvalPreview          transferPreview
	stdoutDir                string
	stdoutDirInfo            os.FileInfo
	archiveDir               string
	archiveDirInfo           os.FileInfo
	destinations             destinationLease
	caseProbe                utils.CaseSensitivityProbe

	// ctx.go for graceful shutdown
	*stop
}

// Chunk contains information about the
// needed bytes
type Chunk struct {
	Bytes    []byte `json:"b,omitempty"`
	Location int64  `json:"l,omitempty"`
}

// FileInfo registers the information about the file
type FileInfo struct {
	Name                    string      `json:"n,omitempty"`
	FolderRemote            string      `json:"fr,omitempty"`
	FolderSource            string      `json:"-"`
	Hash                    []byte      `json:"h,omitempty"`
	ResumeBlockSize         int64       `json:"rbs,omitempty"`
	ResumeHashes            []byte      `json:"rh,omitempty"`
	Size                    int64       `json:"s,omitempty"`
	ModTime                 time.Time   `json:"m,omitempty"`
	IsCompressed            bool        `json:"c,omitempty"`
	IsEncrypted             bool        `json:"e,omitempty"`
	Symlink                 string      `json:"sy,omitempty"`
	Mode                    os.FileMode `json:"md,omitempty"`
	TempFile                bool        `json:"tf,omitempty"`
	IsIgnored               bool        `json:"ig,omitempty"`
	packedPreview           *transferPreview
	sourceInfo              os.FileInfo
	sourceParentInfo        os.FileInfo
	approvedDestinationHash []byte
	tempContentHash         []byte
	tempHashAlgorithm       string
}

// RemoteFileRequest requests specific bytes
type RemoteFileRequest struct {
	CurrentFileChunkRanges    []int64
	FilesToTransferCurrentNum int
	MachineID                 string
	ApprovalOnly              bool `json:"approvalOnly,omitempty"`
}

// SenderInfo lists the files to be transferred
type SenderInfo struct {
	FilesToTransfer        []FileInfo
	EmptyFoldersToTransfer []FileInfo
	TotalNumberFolders     int
	MachineID              string
	SenderApprovalRequired bool `json:"senderApprovalRequired,omitempty"`
	SendingText            bool
	NoCompress             bool
	HashAlgorithm          string
	Preview                *transferPreview `json:"preview,omitempty"`
}

// New establishes a new connection for transferring files between two instances.
func New(ops Options) (c *Client, err error) {
	c = new(Client)
	c.FilesHasFinished = make(map[int]struct{})

	// setup basic info
	c.Options = ops
	if c.Options.MaxArchiveFileBytes == 0 {
		c.Options.MaxArchiveFileBytes = utils.DefaultMaxArchiveFileBytes
	}
	if c.Options.MaxArchiveTotalBytes == 0 {
		c.Options.MaxArchiveTotalBytes = utils.DefaultMaxArchiveTotalBytes
	}
	if c.Options.MaxArchiveBytes == 0 {
		c.Options.MaxArchiveBytes = utils.DefaultMaxArchiveBytes
	}
	if c.Options.MaxArchiveEntries == 0 {
		c.Options.MaxArchiveEntries = utils.DefaultMaxArchiveEntries
	}
	if c.Options.MaxArchiveFileBytes < 0 || c.Options.MaxArchiveTotalBytes < 0 || c.Options.MaxArchiveBytes < 0 || c.Options.MaxArchiveEntries < 0 {
		return nil, fmt.Errorf("archive extraction limits cannot be negative")
	}
	Debug(c.Options.Debug)
	if len(c.Options.SharedSecret) < 6 {
		err = fmt.Errorf("code is too short")
		return
	}
	// Create a hash of part of the shared secret to use as the room name
	hashExtra := "croc"
	roomNameBytes := sha256.Sum256([]byte(c.Options.SharedSecret[:4] + hashExtra))
	c.Options.RoomName = hex.EncodeToString(roomNameBytes[:])

	c.conn = make([]*comm.Comm, 34)

	if c.Options.IsSender && c.Options.ThrottleUpload != "" {
		limit, parseErr := parseUploadLimit(c.Options.ThrottleUpload)
		if parseErr != nil {
			return nil, parseErr
		}
		c.limiter = rate.NewLimiter(rate.Limit(limit), models.TCP_BUFFER_SIZE)
	}

	// initialize pake for recipient
	if !c.Options.IsSender {
		c.Pake, err = pake.InitCurve([]byte(c.Options.SharedSecret[5:]), 0, c.Options.Curve)
	}
	if err != nil {
		return
	}

	c.mutex = &sync.Mutex{}
	c.controlMu = &sync.Mutex{}
	c.fileOps = defaultReceiverFileOperations()
	c.stop = newStop(context.Background())
	return
}
func (c *Client) transferSteps() (bool, bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.Step1ChannelSecured, c.Step2FileInfoTransferred
}

// TransferOptions for sending
type TransferOptions struct {
	PathToFiles      []string
	KeepPathInRemote bool
}

// helper function checking for an empty folder
func isEmptyFolder(folderPath string) (bool, error) {
	f, err := os.Open(folderPath)
	if err != nil {
		return false, err
	}
	defer f.Close()

	_, err = f.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return false, nil
}

func isExcluded(path string, exclusions []string) bool {
	path = strings.ToLower(filepath.ToSlash(path))
	for _, exclusion := range exclusions {
		exclusion = strings.ToLower(strings.TrimSpace(exclusion))
		if exclusion != "" && strings.Contains(path, exclusion) {
			return true
		}
	}
	return false
}

// This function retrieves the important file information
// for every file that will be transferred
func GetFilesInfo(fnames []string, zipfolder bool, ignoreGit bool, exclusions []string) ([]FileInfo, []FileInfo, int, error) {
	return GetFilesInfoWithOutput(fnames, zipfolder, ignoreGit, exclusions, os.Stderr)
}

func GetFilesInfoWithOutput(fnames []string, zipfolder bool, ignoreGit bool, exclusions []string, output io.Writer) ([]FileInfo, []FileInfo, int, error) {
	return GetFilesInfoWithContext(context.Background(), fnames, zipfolder, ignoreGit, exclusions, output, ".")
}

func GetFilesInfoWithContext(ctx context.Context, fnames []string, zipfolder bool, ignoreGit bool, exclusions []string, output io.Writer, tempDir string) (filesInfo []FileInfo, emptyFolders []FileInfo, totalNumberFolders int, err error) {
	// fnames: the relative/absolute paths of files/folders that will be transferred
	totalNumberFolders = 0
	temporaryFiles := make([]temporarySourceFile, 0)
	generatedArchives := make(map[string]struct{})
	var archiveFolders []FileInfo
	completed := false
	defer func() {
		if !completed {
			for _, temporaryFile := range temporaryFiles {
				err = errors.Join(err, removeOwnedTempFile(temporaryFile.path, temporaryFile.info, temporaryFile.hash, temporaryFile.algorithm))
			}
		}
	}()

	var paths []string
	for _, fname := range fnames {
		if err := ctx.Err(); err != nil {
			return nil, nil, 0, err
		}
		if strings.Contains(fname, "*") {
			if _, statErr := os.Lstat(fname); statErr == nil {
				paths = append(paths, fname)
				continue
			}
			matches, errGlob := filepath.Glob(fname)
			if errGlob != nil {
				err = errGlob
				return
			}
			if len(matches) == 0 {
				return nil, nil, 0, fmt.Errorf("no files match pattern %q", fname)
			}
			paths = append(paths, matches...)
			continue
		} else {
			paths = append(paths, fname)
		}
	}
	ignoredPaths := make(map[string]bool)
	if ignoreGit {
		ignoredPaths, err = collectGitIgnoredPaths(ctx, paths)
		if err != nil {
			return
		}
	}
	zipRootCounts := make(map[string]int)
	zipRootUsed := make(map[string]int)
	if zipfolder {
		for _, path := range paths {
			if err := ctx.Err(); err != nil {
				return nil, nil, 0, err
			}
			info, statErr := os.Stat(path)
			if statErr == nil && info.IsDir() {
				baseName := filepath.Base(filepath.Clean(path))
				if baseName == "." || baseName == string(os.PathSeparator) {
					baseName = "root"
				}
				zipRootCounts[strings.ToLower(baseName)]++
			}
		}
	}
	for _, fpath := range paths {
		if err := ctx.Err(); err != nil {
			return nil, nil, 0, err
		}
		stat, errStat := os.Lstat(fpath)

		if errStat != nil {
			err = errStat
			return
		}
		absPath, errAbs := filepath.Abs(fpath)

		if errAbs != nil {
			err = errAbs
			return
		}
		if utils.IsInternalTransferArtifactPath(absPath) {
			continue
		}
		metadata, errMetadata := isGitMetadataPath(absPath, stat)
		if errMetadata != nil {
			return nil, nil, 0, errMetadata
		}
		if metadata {
			continue
		}
		if stat.IsDir() && zipfolder {
			sourceDir, errAbs := filepath.Abs(filepath.Clean(fpath))
			if errAbs != nil {
				return nil, nil, 0, errAbs
			}
			baseName := filepath.Base(sourceDir)
			if baseName == "." || baseName == string(os.PathSeparator) {
				baseName = "root"
			}
			archiveRoot := baseName
			if zipRootCounts[strings.ToLower(baseName)] > 1 {
				parentName := filepath.Base(filepath.Dir(sourceDir))
				if parentName == "." || parentName == string(os.PathSeparator) {
					parentName = "root"
				}
				archiveRoot = fitArchiveRootName(parentName+"-"+baseName, "")
			}
			archiveRootKey := strings.ToLower(archiveRoot)
			if zipRootUsed[archiveRootKey] > 0 {
				baseRoot := archiveRoot
				for suffix := 2; ; suffix++ {
					candidate := fitArchiveRootName(baseRoot, fmt.Sprintf("-%d", suffix))
					candidateKey := strings.ToLower(candidate)
					if zipRootUsed[candidateKey] == 0 {
						archiveRoot = candidate
						archiveRootKey = candidateKey
						break
					}
				}
			}
			zipRootUsed[archiveRootKey]++
			if ignoredPaths[sourceDir] || isExcluded(archiveRoot, exclusions) {
				continue
			}

			archivePrefix := archiveRoot
			if len(archivePrefix) > 220 || !utf8.ValidString(archivePrefix) {
				archivePrefix = "lt-archive"
			}
			tmpFile, errTemp := os.CreateTemp(tempDir, archivePrefix+"-*.zip")
			if errTemp != nil {
				return nil, nil, 0, errTemp
			}
			dest := tmpFile.Name()
			tmpInfo, infoErr := tmpFile.Stat()
			if infoErr != nil {
				return nil, nil, 0, errors.Join(infoErr, tmpFile.Close())
			}
			var packed archivePreviewBuilder
			packed.add(archiveRoot, true)
			var filterErr error
			filter := func(pathName string, info os.FileInfo) bool {
				if isInternalReservation(pathName, info, nil) {
					return true
				}
				if utils.IsInternalTransferArtifactName(info.Name()) {
					return true
				}
				metadata, metadataErr := isGitMetadataPath(pathName, info)
				if metadataErr != nil {
					filterErr = errors.Join(filterErr, fmt.Errorf("inspect source metadata %s: %w", pathName, metadataErr))
					return true
				}
				if metadata {
					return true
				}
				absolutePath, absErr := filepath.Abs(pathName)
				if absErr != nil {
					filterErr = errors.Join(filterErr, fmt.Errorf("resolve source path %s: %w", pathName, absErr))
					return true
				}
				if _, generated := generatedArchives[absolutePath]; generated || (ignoreGit && ignoredPaths[absolutePath]) {
					return true
				}
				relativePath, relErr := filepath.Rel(sourceDir, pathName)
				if relErr != nil {
					filterErr = errors.Join(filterErr, fmt.Errorf("resolve archive path %s: %w", pathName, relErr))
					return true
				}
				archivePath := filepath.ToSlash(filepath.Join(archiveRoot, relativePath))
				if isExcluded(archivePath, exclusions) {
					return true
				}
				packed.add(archivePath, info.IsDir())
				return false
			}
			if err := utils.ZipDirectoryToFileWithContext(ctx, tmpFile, sourceDir, archiveRoot, filter, output); err != nil {
				return nil, nil, 0, err
			}
			stat, errStat = os.Lstat(dest)
			if errStat != nil || !os.SameFile(tmpInfo, stat) {
				err = errors.Join(fmt.Errorf("generated archive changed after creation: %s", dest), errStat)
				return
			}
			temporaryFiles = append(temporaryFiles, temporarySourceFile{path: dest, info: stat})
			temporaryIndex := len(temporaryFiles) - 1
			if filterErr != nil {
				return nil, nil, 0, fmt.Errorf("inspect source paths while creating archive: %w", filterErr)
			}
			archiveRootHandle, rootErr := os.OpenRoot(filepath.Dir(dest))
			if rootErr != nil {
				err = fmt.Errorf("verify generated archive content %s: %w; archive preserved", dest, rootErr)
				return
			}
			archiveHash, hashErr := utils.HashRootFileCtx(ctx, archiveRootHandle, filepath.Base(dest), "xxhash")
			archiveStat, archiveStatErr := archiveRootHandle.Lstat(filepath.Base(dest))
			archiveCloseErr := archiveRootHandle.Close()
			if hashErr == nil {
				temporaryFiles[temporaryIndex].hash = append([]byte(nil), archiveHash...)
				temporaryFiles[temporaryIndex].algorithm = "xxhash"
			}
			verifyErr := errors.Join(hashErr, archiveStatErr, archiveCloseErr)
			if verifyErr != nil || !utils.SameFileSnapshot(stat, archiveStat) {
				err = errors.Join(fmt.Errorf("verify generated archive content %s; archive preserved", dest), verifyErr)
				return
			}
			absPath, errAbs = filepath.Abs(dest)
			if errAbs != nil {
				err = errAbs
				return
			}
			generatedArchives[absPath] = struct{}{}

			sourceParentInfo, sourceInfo, snapshotErr := sourcePathSnapshot(dest, stat)
			if snapshotErr != nil {
				return nil, nil, 0, &FileOperationError{Operation: "inspect generated archive", Path: dest, Err: snapshotErr}
			}
			fInfo := FileInfo{
				Name:              stat.Name(),
				FolderRemote:      "./",
				FolderSource:      filepath.Dir(absPath),
				Size:              stat.Size(),
				ModTime:           stat.ModTime(),
				Mode:              stat.Mode(),
				TempFile:          true,
				IsIgnored:         false,
				packedPreview:     packed.finish(),
				sourceInfo:        sourceInfo,
				sourceParentInfo:  sourceParentInfo,
				tempContentHash:   append([]byte(nil), archiveHash...),
				tempHashAlgorithm: "xxhash",
			}
			archiveFolders = append(archiveFolders, FileInfo{FolderRemote: archiveRoot})
			filesInfo = append(filesInfo, fInfo)
			continue
		}

		if stat.IsDir() {
			err = walkSourcePath(ctx, absPath, stat, func(pathName string, info, parentInfo os.FileInfo, emptyDirectory bool) error {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				metadata, metadataErr := isGitMetadataPath(pathName, info)
				if metadataErr != nil {
					return metadataErr
				}
				if metadata {
					if info.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if isInternalReservation(pathName, info, parentInfo) {
					return nil
				}
				if utils.IsInternalTransferArtifactName(filepath.Base(pathName)) {
					if info.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				absPathWithSeparator := filepath.Dir(absPath)
				if !strings.HasSuffix(absPathWithSeparator, string(os.PathSeparator)) {
					absPathWithSeparator += string(os.PathSeparator)
				}
				if strings.HasSuffix(absPathWithSeparator, string(os.PathSeparator)+string(os.PathSeparator)) {
					absPathWithSeparator = strings.TrimSuffix(absPathWithSeparator, string(os.PathSeparator))
				}
				remoteFolder := strings.TrimPrefix(filepath.Dir(pathName), absPathWithSeparator)
				if !info.IsDir() {
					fInfo := FileInfo{
						Name:             info.Name(),
						FolderRemote:     strings.ReplaceAll(remoteFolder, string(os.PathSeparator), "/") + "/",
						FolderSource:     filepath.Dir(pathName),
						Size:             info.Size(),
						ModTime:          info.ModTime(),
						Mode:             info.Mode(),
						TempFile:         false,
						IsIgnored:        ignoredPaths[pathName],
						sourceInfo:       info,
						sourceParentInfo: parentInfo,
					}
					if (fInfo.IsIgnored && ignoreGit) || isExcluded(fInfo.FolderRemote+fInfo.Name, exclusions) {
						return nil
					}
					if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
						return fmt.Errorf("unsupported file type: %s", pathName)
					}
					filesInfo = append(filesInfo, fInfo)
				} else {
					remoteDir := strings.ReplaceAll(strings.TrimPrefix(pathName, absPathWithSeparator), string(os.PathSeparator), "/") + "/"
					if ignoredPaths[pathName] || isExcluded(remoteDir, exclusions) {
						return filepath.SkipDir
					}
					if emptyDirectory {
						emptyFolders = append(emptyFolders, FileInfo{FolderRemote: remoteDir})
					}
				}
				return nil
			})
			if err != nil {
				return
			}
		} else {
			parentInfo, sourceInfo, snapshotErr := sourcePathSnapshot(absPath, stat)
			if snapshotErr != nil {
				return nil, nil, 0, &FileOperationError{Operation: "inspect source file", Path: absPath, Err: snapshotErr}
			}
			fInfo := FileInfo{
				Name:             stat.Name(),
				FolderRemote:     "./",
				FolderSource:     filepath.Dir(absPath),
				Size:             stat.Size(),
				ModTime:          stat.ModTime(),
				Mode:             stat.Mode(),
				TempFile:         false,
				IsIgnored:        ignoredPaths[absPath],
				sourceInfo:       sourceInfo,
				sourceParentInfo: parentInfo,
			}
			if (fInfo.IsIgnored && ignoreGit) || isExcluded(fInfo.FolderRemote+fInfo.Name, exclusions) {
				continue
			}
			if !stat.Mode().IsRegular() && stat.Mode()&os.ModeSymlink == 0 {
				return nil, nil, 0, fmt.Errorf("unsupported file type: %s", fpath)
			}
			filesInfo = append(filesInfo, fInfo)
		}
	}
	outputFolders := append(append([]FileInfo(nil), emptyFolders...), archiveFolders...)
	if err = validateCollectedOutputPaths(filesInfo, outputFolders); err != nil {
		return
	}
	if err = validateWirePaths(filesInfo, emptyFolders); err != nil {
		return
	}
	totalNumberFolders = countTransferFolders(filesInfo, emptyFolders)
	completed = true
	return
}

func (c *Client) sendCollectFiles(filesInfo []FileInfo) (err error) {
	filesToTransfer := append([]FileInfo(nil), filesInfo...)
	c.mutex.Lock()
	c.FilesToTransfer = filesToTransfer
	c.mutex.Unlock()
	totalFilesSize := int64(0)
	manifestBudget := maxResumeManifestBytes

	for i, fileInfo := range filesToTransfer {
		if err := c.ctxErr(); err != nil {
			return err
		}
		fullPath := filepath.Clean(filepath.Join(fileInfo.FolderSource, fileInfo.Name))
		if len(fileInfo.Name) > c.longestFilename {
			c.longestFilename = len(fileInfo.Name)
		}
		if c.Options.HashAlgorithm == "" {
			c.Options.HashAlgorithm = "xxhash"
		}
		hash, blockSize, digests, processErr := func() (hash []byte, blockSize int64, digests []byte, retErr error) {
			root, err := openSourceRoot(fileInfo)
			if err != nil {
				return nil, 0, nil, err
			}
			defer func() {
				retErr = errors.Join(retErr, root.Close())
			}()
			actual, err := root.Lstat(fileInfo.Name)
			if err != nil {
				return nil, 0, nil, &FileOperationError{Operation: "inspect source file", Path: fullPath, Err: err}
			}
			if fileInfo.sourceInfo != nil && !utils.SameFileSnapshot(fileInfo.sourceInfo, actual) {
				return nil, 0, nil, &FileOperationError{Operation: "inspect source file", Path: fullPath, Err: fmt.Errorf("source file changed since selection")}
			}
			if err := validateSourceMetadata(fullPath, actual, fileInfo); err != nil {
				return nil, 0, nil, err
			}
			if fileInfo.Mode&os.ModeSymlink != 0 {
				log.Debugf("%s is symlink", fileInfo.Name)
				symlink, err := root.Readlink(fileInfo.Name)
				if err != nil {
					return nil, 0, nil, &FileOperationError{Operation: "read source symlink", Path: fullPath, Err: err}
				}
				c.mutex.Lock()
				c.FilesToTransfer[i].Symlink = symlink
				symlinkInfo := c.FilesToTransfer[i]
				c.mutex.Unlock()
				log.Debugf("%+v", symlinkInfo)
			}
			hash, err = c.stop.hashRootFile(root, fileInfo.Name, c.Options.HashAlgorithm)
			if err != nil {
				return nil, 0, nil, &FileOperationError{Operation: "verify source file", Path: fullPath, Err: err}
			}
			if fileInfo.Mode.IsRegular() {
				blockSize, digests, err = buildResumeManifestRoot(c.stop.ctx, root, fileInfo.Name, fileInfo.Size, manifestBudget)
				if err != nil {
					return nil, 0, nil, err
				}
			}
			current, err := root.Lstat(fileInfo.Name)
			if err != nil || !utils.SameFileSnapshot(actual, current) {
				return nil, 0, nil, errors.Join(&FileOperationError{Operation: "inspect source file", Path: fullPath, Err: fmt.Errorf("source file changed while preparing transfer")}, err)
			}
			return hash, blockSize, digests, nil
		}()
		if processErr != nil {
			return processErr
		}
		if fileInfo.TempFile {
			filesInfo[i].tempContentHash = append([]byte(nil), hash...)
			filesInfo[i].tempHashAlgorithm = c.Options.HashAlgorithm
		}
		manifestBudget -= len(digests)
		c.mutex.Lock()
		c.FilesToTransfer[i].Hash = hash
		c.FilesToTransfer[i].ResumeBlockSize = blockSize
		c.FilesToTransfer[i].ResumeHashes = digests
		hashedInfo := c.FilesToTransfer[i]
		c.mutex.Unlock()
		totalFilesSize += fileInfo.Size
		log.Debugf("hashed %s to %x using %s", fullPath, hash, c.Options.HashAlgorithm)
		log.Debugf("file %d info: %+v", i, hashedInfo)
		fmt.Fprintf(c.stderr(), "\r                                 ")
		fmt.Fprintf(c.stderr(), "\rPreparing %d files (%s)", i+1, utils.ByteCountDecimal(totalFilesSize))
	}
	log.Debugf("longestFilename: %+v", c.longestFilename)
	fname := fmt.Sprintf("%d files", len(c.FilesToTransfer))
	folderName := fmt.Sprintf("%d folders", c.TotalNumberFolders)
	if len(c.FilesToTransfer) == 1 {
		fname = fmt.Sprintf("'%s'", previewText(c.FilesToTransfer[0].Name, 56))
	}
	if strings.HasPrefix(fname, "'croc-stdin-") {
		fname = "'stdin'"
		if c.Options.SendingText {
			fname = "'text'"
		}
	}

	fmt.Fprintf(c.stderr(), "\r                                 ")
	if c.TotalNumberFolders > 0 {
		fmt.Fprintf(c.stderr(), "\rReady to send %s and %s (%s)\n", fname, folderName, utils.ByteCountDecimal(totalFilesSize))
	} else {
		fmt.Fprintf(c.stderr(), "\rReady to send %s (%s)\n", fname, utils.ByteCountDecimal(totalFilesSize))
	}
	return
}

func (c *Client) setupLocalRelay() {
	// setup the relay locally
	firstPort, _ := strconv.Atoi(c.Options.RelayPorts[0])
	openPorts := utils.FindOpenPorts("127.0.0.1", firstPort, len(c.Options.RelayPorts))
	if len(openPorts) < len(c.Options.RelayPorts) {
		panic("not enough open ports to run local relay")
	}
	for i, port := range openPorts {
		c.Options.RelayPorts[i] = fmt.Sprint(port)
	}
	for _, port := range c.Options.RelayPorts {
		go func(portStr string) {
			debugString := "warn"
			if c.Options.Debug {
				debugString = "debug"
			}
			err := c.stop.run(
				debugString,
				"127.0.0.1",
				portStr,
				c.Options.RelayPassword,
				strings.Join(c.Options.RelayPorts[1:], ","))
			if err != nil {
				panic(err)
			}
		}(port)
	}
}

func (c *Client) broadcastOnLocalNetwork(useipv6 bool) {
	var timeLimit time.Duration
	// if we don't use an external relay, the broadcast messages need to be sent continuously
	if c.Options.OnlyLocal {
		timeLimit = -1 * time.Second
	} else {
		timeLimit = 30 * time.Second
	}
	// look for peers first
	settings := peerdiscovery.Settings{
		Limit:     -1,
		Payload:   []byte("croc" + c.Options.RelayPorts[0]),
		Delay:     20 * time.Millisecond,
		TimeLimit: timeLimit,
		StopChan:  c.stop.stopChan,
	}
	if useipv6 {
		settings.IPVersion = peerdiscovery.IPv6
	} else {
		settings.MulticastAddress = c.Options.MulticastAddress
	}

	discoveries, err := peerdiscovery.Discover(settings)
	log.Debugf("discoveries: %+v", discoveries)

	if err != nil {
		log.Debug(err)
	}
}

func (c *Client) transferOverLocalRelay(errchan chan<- error) {
	time.Sleep(500 * time.Millisecond)
	log.Debug("establishing connection")
	var banner string
	conn, banner, ipaddr, err := tcp.ConnectToTCPServerCtx(c.stop.ctx, "127.0.0.1:"+c.Options.RelayPorts[0], c.Options.RelayPassword, c.Options.RoomName)
	log.Debugf("banner: %s", banner)
	if err != nil {
		err = fmt.Errorf("could not connect to 127.0.0.1:%s: %w", c.Options.RelayPorts[0], err)
		log.Debug(err)
		// not really an error because it will try to connect over the actual relay
		return
	}
	log.Debugf("local connection established: %+v", conn)
	for {
		if err := c.ctxErr(); err != nil {
			errchan <- err
			return
		}
		data, _ := conn.Receive()
		if bytes.Equal(data, handshakeRequest) {
			break
		} else if bytes.Equal(data, []byte{1}) {
			log.Trace("got ping")
		} else {
			log.Debugf("instead of handshake got: %s", data)
		}
	}
	c.conn[0] = conn
	log.Debug("exchanged header message")
	c.Options.RelayAddress = "127.0.0.1"
	c.Options.RelayPorts = strings.Split(banner, ",")
	if c.Options.NoMultiplexing {
		log.Debug("no multiplexing")
		c.Options.RelayPorts = []string{c.Options.RelayPorts[0]}
	}
	c.ExternalIP = ipaddr
	errchan <- c.transfer()
}

// Send will send the specified file
func (c *Client) Send(filesInfo []FileInfo, emptyFoldersToTransfer []FileInfo, totalNumberFolders int) (err error) {
	go c.stop.done()
	defer func() {
		c.stop.Cancel()
		c.closeConnections()
		c.sendWG.Wait()
	}()
	c.stop.startIdleMonitor(func(idleFor time.Duration) {
		c.abortTransfer("transfer stalled for %s", idleFor.Round(time.Second))
	})
	c.EmptyFoldersToTransfer = emptyFoldersToTransfer
	c.TotalNumberFolders = totalNumberFolders
	c.TotalNumberOfContents = len(filesInfo)
	err = c.sendCollectFiles(filesInfo)
	if err != nil {
		return
	}
	if !c.Options.SilenceInstructions {
		fmt.Fprintf(c.stderr(), "Waiting for receiver...\n")
		flags := &strings.Builder{}
		if c.Options.RelayAddress != models.DEFAULT_RELAY && !c.Options.OnlyLocal {
			flags.WriteString("--relay " + c.Options.RelayAddress + " ")
		}
		if c.Options.RelayPassword != models.DEFAULT_PASSPHRASE {
			flags.WriteString("--pass " + c.Options.RelayPassword + " ")
		}
		fmt.Fprintf(c.stderr(), `Code is: %[1]s

On the other computer run:
(For Windows)
    croc %[2]s%[1]s
(For Linux/macOS)
    CROC_SECRET=%[1]q croc %[2]s
`, c.Options.SharedSecret, flags.String())
		if !c.Options.DisableClipboard {
			clipboardText := c.Options.SharedSecret
			if c.Options.ExtendedClipboard {
				clipboardText = fmt.Sprintf("CROC_SECRET=%q croc %s", c.Options.SharedSecret, strings.TrimSpace(flags.String()))
			}
			copyToClipboard(clipboardText, c.Options.Quiet, c.Options.ExtendedClipboard)
		}
		if c.Options.ShowQrCode {
			showReceiveCommandQrCode(fmt.Sprintf("%[1]s", c.Options.SharedSecret))
		}
		if c.Options.Ask {
			machid, _ := machineid.ID()
			fmt.Fprintf(c.stderr(), "\rYour machine ID is '%s'\n", machid)
		}
	}
	// c.spinner.Suffix = " waiting for recipient..."
	// c.spinner.Start()
	// create channel for quitting
	// connect to the relay for messaging
	errchan := make(chan error, 1)

	if !c.Options.DisableLocal {
		// add two things to the error channel
		errchan = make(chan error, 2)
		c.setupLocalRelay()
		// broadcast on ipv4
		go c.broadcastOnLocalNetwork(false)
		// broadcast on ipv6
		go c.broadcastOnLocalNetwork(true)
		go c.transferOverLocalRelay(errchan)
	}

	if !c.Options.OnlyLocal {
		go func() {
			var ipaddr, banner string
			var conn *comm.Comm
			durations := []time.Duration{100 * time.Millisecond, 5 * time.Second}
			for i, address := range []string{c.Options.RelayAddress6, c.Options.RelayAddress} {
				if address == "" {
					continue
				}
				host, port, _ := net.SplitHostPort(address)
				log.Debugf("host: '%s', port: '%s'", host, port)
				// Default port to :9009
				if port == "" {
					host = address
					port = models.DEFAULT_PORT
				}
				log.Debugf("got host '%v' and port '%v'", host, port)
				address = net.JoinHostPort(host, port)
				log.Debugf("trying connection to %s", address)
				conn, banner, ipaddr, err = tcp.ConnectToTCPServerCtx(c.stop.ctx, address, c.Options.RelayPassword, c.Options.RoomName, durations[i])
				if err == nil {
					c.Options.RelayAddress = address
					break
				}
				log.Debugf("could not establish '%s'", address)
			}
			if conn == nil && err == nil {
				err = fmt.Errorf("could not connect")
			}
			if err != nil {
				err = fmt.Errorf("could not connect to %s: %w", c.Options.RelayAddress, err)
				log.Debug(err)
				errchan <- err
				return
			}
			log.Debugf("banner: %s", banner)
			log.Debugf("connection established: %+v", conn)
			var kB []byte
			B, _ := pake.InitCurve([]byte(c.Options.SharedSecret[5:]), 1, c.Options.Curve)
			for {
				if err := c.ctxErr(); err != nil {
					errchan <- err
					return
				}
				var dataMessage SimpleMessage
				log.Trace("waiting for bytes")
				data, errConn := conn.Receive()
				if errConn != nil {
					log.Tracef("[%+v] had error: %s", conn, errConn.Error())
				}
				json.Unmarshal(data, &dataMessage)
				log.Tracef("data: %+v '%s'", data, data)
				log.Tracef("dataMessage: %s", dataMessage)
				log.Tracef("kB: %x", kB)
				// if kB not null, then use it to decrypt
				if kB != nil {
					var decryptErr error
					var dataDecrypt []byte
					dataDecrypt, decryptErr = crypt.Decrypt(data, kB)
					if decryptErr != nil {
						log.Tracef("error decrypting: %v: '%s'", decryptErr, data)
						// relay sent a message encrypted with an invalid key.
						// consider this a security issue and abort
						if strings.Contains(decryptErr.Error(), "message authentication failed") {
							errchan <- decryptErr
							return
						}
					} else {
						// copy dataDecrypt to data
						data = dataDecrypt
						log.Tracef("decrypted: %s", data)
					}
				}
				if bytes.Equal(data, ipRequest) {
					log.Tracef("got ipRequest")
					// recipient wants to try to connect to local ips
					var ips []string
					// only get local ips if the local is enabled
					if !c.Options.DisableLocal {
						// get list of local ips
						ips, err = utils.GetLocalIPs()
						if err != nil {
							log.Tracef("error getting local ips: %v", err)
						}
						// prepend the port that is being listened to
						ips = append([]string{c.Options.RelayPorts[0]}, ips...)
					}
					log.Tracef("sending ips: %+v", ips)
					bips, errIps := json.Marshal(ips)
					if errIps != nil {
						log.Tracef("error marshalling ips: %v", errIps)
					}
					bips, errIps = crypt.Encrypt(bips, kB)
					if errIps != nil {
						log.Tracef("error encrypting ips: %v", errIps)
					}
					if err = conn.Send(bips); err != nil {
						log.Errorf("error sending: %v", err)
					}
				} else if dataMessage.Kind == "pake1" {
					log.Trace("got pake1")
					var pakeError error
					pakeError = B.Update(dataMessage.Bytes)
					if pakeError == nil {
						kB, pakeError = B.SessionKey()
						if pakeError == nil {
							log.Tracef("dataMessage kB: %x", kB)
							dataMessage.Bytes = B.Bytes()
							dataMessage.Kind = "pake2"
							data, _ = json.Marshal(dataMessage)
							if pakeError = conn.Send(data); err != nil {
								log.Errorf("dataMessage error sending: %v", err)
							}
						}

					}
				} else if bytes.Equal(data, handshakeRequest) {
					log.Trace("got handshake")
					break
				} else if bytes.Equal(data, []byte{1}) {
					log.Trace("got ping")
					continue
				} else {
					log.Tracef("[%+v] got weird bytes: %+v", conn, data)
					// throttle the reading
					errchan <- fmt.Errorf("gracefully refusing using the public relay")
					return
				}
			}

			c.conn[0] = conn
			c.Options.RelayPorts = strings.Split(banner, ",")
			if c.Options.NoMultiplexing {
				log.Debug("no multiplexing")
				c.Options.RelayPorts = []string{c.Options.RelayPorts[0]}
			}
			c.ExternalIP = ipaddr
			log.Debug("exchanged header message")
			errchan <- c.transfer()
		}()
	}

	err = <-errchan
	if err == nil {
		return // no error
	} else {
		log.Debugf("error from errchan: %v", err)
		if strings.Contains(err.Error(), "could not secure channel") {
			return err
		}
	}
	if !c.Options.DisableLocal {
		if strings.Contains(err.Error(), "refusing files") || strings.Contains(err.Error(), "EOF") || strings.Contains(err.Error(), "bad password") || strings.Contains(err.Error(), "message authentication failed") {
			errchan <- err
		}
		err = <-errchan
	}
	return err
}

func showReceiveCommandQrCode(command string) {
	qrCode, err := qrcode.New(command, qrcode.Medium)
	if err == nil {
		fmt.Println(qrCode.ToSmallString(false))
	}
}

// Receive will receive a file
func (c *Client) Receive() (err error) {
	go c.stop.done()
	defer func() {
		c.stop.Cancel()
		c.closeConnections()
		c.receiveWG.Wait()
		err = errors.Join(err, c.cleanupReceiveFiles())
	}()
	c.stop.startIdleMonitor(func(idleFor time.Duration) {
		c.abortTransfer("transfer stalled for %s", idleFor.Round(time.Second))
	})
	if !c.Options.SilenceInstructions {
		fmt.Fprintf(c.stderr(), "connecting...")
	}
	// recipient will look for peers first
	// and continue if it doesn't find any within 100 ms
	usingLocal := false
	isIPset := false

	if c.Options.OnlyLocal || c.Options.IP != "" {
		c.Options.RelayAddress = ""
		c.Options.RelayAddress6 = ""
	}

	if c.Options.IP != "" {
		// check ip version
		if strings.Count(c.Options.IP, ":") >= 2 {
			log.Debug("assume ipv6")
			c.Options.RelayAddress6 = c.Options.IP
		}
		if strings.Contains(c.Options.IP, ".") {
			log.Debug("assume ipv4")
			c.Options.RelayAddress = c.Options.IP
		}
		isIPset = true
	}

	if !c.Options.DisableLocal && !isIPset {
		log.Debug("attempt to discover peers")
		var discoveries []peerdiscovery.Discovered
		var wgDiscovery sync.WaitGroup
		var dmux sync.Mutex
		wgDiscovery.Add(2)
		go func() {
			defer wgDiscovery.Done()
			ipv4discoveries, err1 := peerdiscovery.Discover(peerdiscovery.Settings{
				Limit:            1,
				Payload:          []byte("ok"),
				Delay:            20 * time.Millisecond,
				TimeLimit:        200 * time.Millisecond,
				MulticastAddress: c.Options.MulticastAddress,
				StopChan:         c.stop.stopChan,
			})
			if err1 == nil && len(ipv4discoveries) > 0 {
				dmux.Lock()
				err = err1
				discoveries = append(discoveries, ipv4discoveries...)
				dmux.Unlock()
			}
		}()
		go func() {
			defer wgDiscovery.Done()
			ipv6discoveries, err1 := peerdiscovery.Discover(peerdiscovery.Settings{
				Limit:     1,
				Payload:   []byte("ok"),
				Delay:     20 * time.Millisecond,
				TimeLimit: 200 * time.Millisecond,
				IPVersion: peerdiscovery.IPv6,
				StopChan:  c.stop.stopChan,
			})
			if err1 == nil && len(ipv6discoveries) > 0 {
				dmux.Lock()
				err = err1
				discoveries = append(discoveries, ipv6discoveries...)
				dmux.Unlock()
			}
		}()
		wgDiscovery.Wait()

		if err == nil && len(discoveries) > 0 {
			log.Debugf("all discoveries: %+v", discoveries)
			for i := 0; i < len(discoveries); i++ {
				log.Debugf("discovery %d has payload: %+v", i, discoveries[i])
				if !bytes.HasPrefix(discoveries[i].Payload, []byte("croc")) {
					log.Debug("skipping discovery")
					continue
				}
				log.Debug("switching to local")
				portToUse := string(bytes.TrimPrefix(discoveries[i].Payload, []byte("croc")))
				if portToUse == "" {
					portToUse = models.DEFAULT_PORT
				}
				address := net.JoinHostPort(discoveries[i].Address, portToUse)
				errPing := tcp.PingServer(address)
				if errPing == nil {
					log.Debugf("successfully pinged '%s'", address)
					c.Options.RelayAddress = address
					c.ExternalIPConnected = c.Options.RelayAddress
					c.Options.RelayAddress6 = ""
					usingLocal = true
					break
				} else {
					log.Debugf("could not ping: %+v", errPing)
				}
			}
		}
		log.Debugf("discoveries: %+v", discoveries)
		log.Debug("establishing connection")
	}
	var banner string
	durations := []time.Duration{200 * time.Millisecond, 5 * time.Second}
	err = fmt.Errorf("found no addresses to connect")
	for i, address := range []string{c.Options.RelayAddress6, c.Options.RelayAddress} {
		if address == "" {
			continue
		}
		var host, port string
		host, port, _ = net.SplitHostPort(address)
		// Default port to :9009
		if port == "" {
			host = address
			port = models.DEFAULT_PORT
		}
		log.Debugf("got host '%v' and port '%v'", host, port)
		address = net.JoinHostPort(host, port)
		log.Debugf("trying connection to %s", address)
		c.conn[0], banner, c.ExternalIP, err = tcp.ConnectToTCPServerCtx(c.stop.ctx, address, c.Options.RelayPassword, c.Options.RoomName, durations[i])
		if err == nil {
			c.Options.RelayAddress = address
			break
		}
		log.Debugf("could not establish '%s'", address)
	}
	if err != nil {
		err = fmt.Errorf("could not connect to %s: %w", c.Options.RelayAddress, err)
		log.Debug(err)
		return
	}
	log.Debugf("receiver connection established: %+v", c.conn[0])
	log.Debugf("banner: %s", banner)

	if c.Options.TestFlag {
		log.Debugf("TEST FLAG ENABLED, TESTING LOCAL IPS")
	}
	if c.Options.TestFlag || (!usingLocal && !c.Options.DisableLocal && !isIPset) {
		// ask the sender for their local ips and port
		// and try to connect to them
		var ips []string
		err = func() (err error) {
			var A *pake.Pake
			var data []byte
			A, err = pake.InitCurve([]byte(c.Options.SharedSecret[5:]), 0, c.Options.Curve)
			if err != nil {
				return err
			}
			dataMessage := SimpleMessage{
				Bytes: A.Bytes(),
				Kind:  "pake1",
			}
			data, _ = json.Marshal(dataMessage)
			if err = c.conn[0].Send(data); err != nil {
				log.Errorf("dataMessage send error: %v", err)
				return
			}
			data, err = c.conn[0].Receive()
			if err != nil {
				return
			}
			err = json.Unmarshal(data, &dataMessage)
			if err != nil || dataMessage.Kind != "pake2" {
				log.Debugf("data: %s", data)
				return fmt.Errorf("dataMessage %s pake failed", ipRequest)
			}
			err = A.Update(dataMessage.Bytes)
			if err != nil {
				return
			}
			var kA []byte
			kA, err = A.SessionKey()
			if err != nil {
				return
			}
			log.Debugf("dataMessage kA: %x", kA)

			// secure ipRequest
			data, err = crypt.Encrypt([]byte(ipRequest), kA)
			if err != nil {
				return
			}
			log.Debug("sending ips?")
			if err = c.conn[0].Send(data); err != nil {
				log.Errorf("ips send error: %v", err)
			}
			data, err = c.conn[0].Receive()
			if err != nil {
				return
			}
			data, err = crypt.Decrypt(data, kA)
			if err != nil {
				return
			}
			log.Debugf("ips data: %s", data)
			if err = json.Unmarshal(data, &ips); err != nil {
				log.Debugf("ips unmarshal error: %v", err)
			}
			return
		}()

		if len(ips) > 1 {
			port := ips[0]
			ips = ips[1:]
			for _, ip := range ips {
				ipv4Addr, ipv4Net, errNet := net.ParseCIDR(fmt.Sprintf("%s/24", ip))
				log.Debugf("ipv4Add4: %+v, ipv4Net: %+v, err: %+v", ipv4Addr, ipv4Net, errNet)

				// For peer-to-peer connectivity within a LAN, the sender and receiver don't need to be on the same subnet.
				// Even with NAT routers in their respective local networks,
				// a receiver behind NAT can establish direct access to the sender without requiring internet connectivity.
				// Conversely, the local networks on the sender and receiver may overlap but not be connected.
				// This often occurs with 192.168.0.0/30 and 192.168.1.0/30 subnets.

				// localIps, _ := utils.GetLocalIPs()
				// haveLocalIP := false
				// for _, localIP := range localIps {
				// 	localIPparsed := net.ParseIP(localIP)
				// 	log.Debugf("localIP: %+v, localIPparsed: %+v", localIP, localIPparsed)
				// 	if ipv4Net.Contains(localIPparsed) {
				// 		haveLocalIP = true
				// 		log.Debugf("ip: %+v is a local IP", ip)
				// 		break
				// 	}
				// }
				// if !haveLocalIP {
				// 	log.Debugf("%s is not a local IP, skipping", ip)
				// 	continue
				// }

				serverTry := net.JoinHostPort(ip, port)
				conn, banner2, externalIP, errConn := tcp.ConnectToTCPServerCtx(c.stop.ctx, serverTry, c.Options.RelayPassword, c.Options.RoomName, 500*time.Millisecond)
				if errConn != nil {
					log.Debug(errConn)
					log.Debug("could not connect to " + serverTry)
					continue
				}
				log.Debugf("local connection established to %s", serverTry)
				log.Debugf("banner: %s", banner2)
				// reset to the local port
				banner = banner2
				c.Options.RelayAddress = serverTry
				c.ExternalIP = externalIP
				c.conn[0].Close()
				c.conn[0] = nil
				c.conn[0] = conn
				break
			}
		}
	}

	if err = c.conn[0].Send(handshakeRequest); err != nil {
		log.Errorf("handshake send error: %v", err)
	}
	c.Options.RelayPorts = strings.Split(banner, ",")
	if c.Options.NoMultiplexing {
		log.Debug("no multiplexing")
		c.Options.RelayPorts = []string{c.Options.RelayPorts[0]}
	}
	log.Debug("exchanged header message")
	if !c.Options.SilenceInstructions {
		fmt.Fprintf(c.stderr(), "\rsecuring channel...")
	}
	err = c.transfer()
	if localErr := c.transferError(); localErr != nil {
		err = localErr
	}
	if err == nil && c.numberOfTransferredFiles+len(c.EmptyFoldersToTransfer) == 0 {
		fmt.Fprintf(c.stderr(), "\rNo files transferred.\n")
	}
	return
}

// sendControl sends a protocol message on the control channel (conn[0]).
// Control messages may be emitted by multiple transfer goroutines.
func (c *Client) sendControl(m message.Message) error {
	return c.sendControlContext(c.stop.ctx, m)
}

func (c *Client) sendControlContext(ctx context.Context, m message.Message) error {
	if c.controlMu != nil {
		c.controlMu.Lock()
		defer c.controlMu.Unlock()
	}
	if c.conn == nil || len(c.conn) == 0 || c.conn[0] == nil {
		return fmt.Errorf("control channel is not connected")
	}
	conn := c.conn[0]
	timeout := 60 * time.Second
	if m.Type == message.TypeError {
		// Best-effort notification must remain possible after cancellation.
		ctx = context.Background()
		timeout = time.Second
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	payload, err := message.Encode(c.Key, m)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = conn.WriteContext(ctx, payload, deadline)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

const (
	progressReportInterval = 200 * time.Millisecond
	progressReportBatch    = int64(1 << 20)
)

func (c *Client) startProgressReporter() {
	c.progressOnce.Do(func() {
		c.progressFlush = make(chan chan struct{})
		go func() {
			ticker := time.NewTicker(progressReportInterval)
			defer ticker.Stop()
			for {
				select {
				case <-c.stop.ctx.Done():
					return
				case done := <-c.progressFlush:
					c.flushProgressBatch()
					close(done)
				case <-ticker.C:
					c.flushProgressBatch()
				}
			}
		}()
	})
}

func (c *Client) reportProgress(bytes int64) {
	if bytes > 0 {
		atomic.AddInt64(&c.progressPending, bytes)
	}
}

func (c *Client) flushProgressBatch() {
	for {
		pending := atomic.SwapInt64(&c.progressPending, 0)
		if pending <= 0 {
			return
		}
		for pending > 0 {
			batch := pending
			if batch > progressReportBatch {
				batch = progressReportBatch
			}
			if err := c.sendControl(message.Message{
				Type: message.TypeProgress,
				Num:  int(batch),
			}); err != nil {
				log.Debugf("failed to report transfer progress: %v", err)
				return
			}
			pending -= batch
		}
	}
}

func (c *Client) flushProgress() {
	if c.progressFlush == nil {
		return
	}
	done := make(chan struct{})
	select {
	case c.progressFlush <- done:
	case <-c.stop.ctx.Done():
		return
	}
	select {
	case <-done:
	case <-c.stop.ctx.Done():
	}
}

// armFinishHandshakeWatchdog re-enables idle monitoring with a short timeout
// while waiting for close/finished acknowledgements after data transfer ends.
func (c *Client) armFinishHandshakeWatchdog() {
	if c.stop == nil {
		return
	}
	c.stop.setIdleTimeout(15 * time.Second)
	c.stop.setIdleActive(true)
}

func (c *Client) transfer() (err error) {
	// connect to the server

	// quit with c.quit <- true
	c.quit = make(chan bool)

	// if recipient, initialize with sending pake information
	log.Debug("ready")
	if !c.Options.IsSender && !c.Step1ChannelSecured {
		err = c.sendControl(message.Message{
			Type:   message.TypePAKE,
			Bytes:  c.Pake.Bytes(),
			Bytes2: []byte(c.Options.Curve),
		})
		if err != nil {
			return
		}
	}

	// listen for incoming messages and process them
	for {
		if e := c.ctxErr(); e != nil {
			log.Tracef("transfer: %v", e)
			err = e
			break
		}
		var data []byte
		var done bool
		data, err = c.conn[0].Receive()
		if err != nil {
			log.Debugf("got error receiving: %v", err)
			if !c.Step1ChannelSecured {
				err = fmt.Errorf("could not secure channel")
			}
			break
		}
		c.stop.touch()
		if bytes.Equal(data, []byte{1}) {
			// Keepalive from the relay while the peer has not joined yet.
			log.Trace("got control ping")
			continue
		}
		done, err = c.processMessage(data)
		if err != nil {
			log.Debugf("data: %s", data)
			log.Debugf("got error processing: %v", err)
			break
		}
		if done {
			break
		}
	}
	// If the transfer already completed successfully, keep that status even when
	// the parent context is canceled during teardown (e.g. finish watchdog).
	if errCtx := c.ctxErr(); errCtx != nil && !c.SuccessfulTransfer && err == nil {
		err = errCtx
	}
	// purge errors that come from successful transfer
	if c.SuccessfulTransfer {
		if err != nil {
			log.Debugf("purging error: %s", err)
		}
		err = nil
	}
	if localErr := c.transferError(); localErr != nil {
		err = localErr
	}
	if c.Options.IsSender && c.SuccessfulTransfer {
		for _, file := range c.FilesToTransfer {
			if file.TempFile {
				archivePath := filepath.Join(file.FolderSource, file.Name)
				if removeErr := RemoveTemporaryFile(file); removeErr != nil {
					log.Warnf("could not remove temporary archive %s: %v", archivePath, removeErr)
				}
			}
		}
	}

	if err != nil && strings.Contains(err.Error(), "pake not successful") {
		log.Debugf("pake error: %s", err.Error())
		err = fmt.Errorf("password mismatch")
	}
	if err != nil && strings.Contains(err.Error(), "unexpected end of JSON input") {
		log.Debugf("error: %s", err.Error())
		err = fmt.Errorf("room (secure channel) not ready, maybe peer disconnected")
	}
	if err != nil {
		var fileErr *FileOperationError
		if errors.As(err, &fileErr) {
			if c.transferError() == nil {
				c.abortTransferWithError(err)
			}
		} else if c.transferError() == nil {
			c.SendError()
		}
	}
	return
}

func (c *Client) createEmptyFolder(i int) (err error) {
	folderPath := c.EmptyFoldersToTransfer[i].FolderRemote
	root, err := os.OpenRoot(".")
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	if err := ensureEmptyFolder(root, folderPath); err != nil {
		return err
	}
	fmt.Fprintf(c.stderr(), "%s\n", c.EmptyFoldersToTransfer[i].FolderRemote)
	c.bar = progressbar.NewOptions64(1,
		progressbar.OptionOnCompletion(func() {
			c.fmtPrintUpdate()
		}),
		progressbar.OptionSetWidth(20),
		progressbar.OptionSetDescription(" "),
		progressbar.OptionSetRenderBlankState(true),
		progressbar.OptionShowBytes(true),
		progressbar.OptionShowCount(),
		progressbar.OptionSetWriter(c.stderr()),
		progressbar.OptionSetVisibility(!c.Options.SendingText),
	)
	c.bar.Finish()
	return
}

func supportedHashAlgorithm(algorithm string) bool {
	switch algorithm {
	case "", "imohash", "md5", "xxhash", "highway":
		return true
	default:
		return false
	}
}

func (c *Client) processMessageFileInfo(m message.Message) (done bool, err error) {
	if c.Options.IsSender || c.Step2FileInfoTransferred {
		return true, fmt.Errorf("invalid transfer approval or duplicate file information")
	}
	if len(m.Bytes) > maxSenderManifestBytes {
		return true, fmt.Errorf("sender manifest exceeds %d bytes", maxSenderManifestBytes)
	}
	var senderFields map[string]json.RawMessage
	if err := json.Unmarshal(m.Bytes, &senderFields); err != nil {
		return true, fmt.Errorf("invalid sender information: %w", err)
	}
	for field := range senderFields {
		if strings.EqualFold(field, "ask") {
			return true, fmt.Errorf("unsupported legacy sender approval field")
		}
	}
	var senderInfo SenderInfo
	err = json.Unmarshal(m.Bytes, &senderInfo)
	if err != nil {
		log.Debug(err)
		return
	}
	if len(senderInfo.FilesToTransfer) == 0 && len(senderInfo.EmptyFoldersToTransfer) == 0 {
		return true, fmt.Errorf("invalid sender information: transfer manifest is empty")
	}
	if len(senderInfo.FilesToTransfer)+len(senderInfo.EmptyFoldersToTransfer) > maxSenderManifestEntries {
		return true, fmt.Errorf("invalid sender information: transfer manifest exceeds %d entries", maxSenderManifestEntries)
	}
	if senderInfo.TotalNumberFolders < 0 {
		return true, fmt.Errorf("invalid sender information: negative folder count")
	}
	if !supportedHashAlgorithm(senderInfo.HashAlgorithm) {
		return true, fmt.Errorf("invalid sender information: unsupported hash algorithm %q", senderInfo.HashAlgorithm)
	}
	const maxInt64 = int64(^uint64(0) >> 1)
	var manifestSize int64
	for _, file := range senderInfo.FilesToTransfer {
		if file.Size < 0 || file.Size > maxInt64-manifestSize {
			return true, fmt.Errorf("invalid sender information: file sizes exceed the supported range")
		}
		manifestSize += file.Size
	}
	if err := sanitizeSenderPaths(senderInfo.FilesToTransfer, senderInfo.EmptyFoldersToTransfer); err != nil {
		return true, &FileOperationError{Operation: "validate transfer manifest", Path: ".", Err: err}
	}
	senderInfo.TotalNumberFolders = countTransferFolders(senderInfo.FilesToTransfer, senderInfo.EmptyFoldersToTransfer)
	if !senderInfo.SendingText {
		for _, file := range senderInfo.FilesToTransfer {
			if file.TempFile && file.Size > c.Options.MaxArchiveBytes {
				return true, &FileOperationError{Operation: "validate archive size", Path: file.Name, Err: fmt.Errorf("archive exceeds configured compressed size limit: %d bytes, limit is %d bytes", file.Size, c.Options.MaxArchiveBytes)}
			}
		}
	}
	c.Options.SendingText = senderInfo.SendingText
	c.Options.NoCompress = senderInfo.NoCompress
	c.Options.HashAlgorithm = senderInfo.HashAlgorithm
	c.EmptyFoldersToTransfer = senderInfo.EmptyFoldersToTransfer
	c.TotalNumberFolders = senderInfo.TotalNumberFolders
	c.FilesToTransfer = senderInfo.FilesToTransfer
	c.TotalNumberOfContents = 0
	if c.FilesToTransfer != nil {
		c.TotalNumberOfContents += len(c.FilesToTransfer)
	}
	if c.EmptyFoldersToTransfer != nil {
		c.TotalNumberOfContents += len(c.EmptyFoldersToTransfer)
	}

	if c.Options.HashAlgorithm == "" {
		c.Options.HashAlgorithm = "xxhash"
	}
	log.Debugf("using hash algorithm: %s", c.Options.HashAlgorithm)
	if c.Options.NoCompress {
		log.Debug("disabling compression")
	}
	if c.Options.SendingText {
		c.Options.Stdout = true
	}
	fname := fmt.Sprintf("%d files", len(c.FilesToTransfer))
	folderName := fmt.Sprintf("%d folders", c.TotalNumberFolders)
	if len(c.FilesToTransfer) == 1 {
		fname = fmt.Sprintf("'%s'", previewText(c.FilesToTransfer[0].Name, 56))
	}
	totalSize := int64(0)
	for i, fi := range c.FilesToTransfer {
		totalSize += fi.Size
		if len(fi.Name) > c.longestFilename {
			c.longestFilename = len(fi.Name)
		}
		if strings.HasPrefix(fi.Name, "croc-stdin-") && c.Options.SendingText {
			c.FilesToTransfer[i].Name, err = utils.RandomFileName()
			if err != nil {
				return
			}
		}
	}

	action := "Accept"
	if c.Options.SendingText {
		action = "Display"
		fname = "text message"
	}
	if !c.Options.NoPrompt || c.Options.Ask {
		if c.Options.Ask {
			machID, _ := machineid.ID()
			preview := buildTransferPreview(c.FilesToTransfer, c.EmptyFoldersToTransfer, c.TotalNumberFolders)
			if preview.Archives > 0 && senderInfo.Preview != nil {
				packed := *senderInfo.Preview
				packed.Archives = preview.Archives
				packed.Bytes = preview.Bytes
				packed.Unverified = true
				if len(packed.Entries) > maxPreviewRows {
					packed.Entries = packed.Entries[:maxPreviewRows]
				}
				packed.Files = min(max(0, packed.Files), maxSenderManifestEntries)
				packed.Folders = min(max(0, packed.Folders), maxSenderManifestEntries-packed.Files)
				preview = packed
			}
			fmt.Fprintf(os.Stderr, "Your machine id is '%s'.\n", previewText(machID, 56))
			writeTransferPreview(os.Stderr, preview, c.Options.SendingText, approvalPreviewWidth())
			fmt.Fprintf(os.Stderr, "%s from machine '%s'? (Y/n) ", action, previewText(senderInfo.MachineID, 56))
		} else if c.TotalNumberFolders > 0 {
			fmt.Fprintf(os.Stderr, "\r%s %s and %s (%s)? (Y/n) ", action, fname, folderName, utils.ByteCountDecimal(totalSize))
		} else {
			fmt.Fprintf(os.Stderr, "\r%s %s (%s)? (Y/n) ", action, fname, utils.ByteCountDecimal(totalSize))
		}
		input, inputErr := utils.ReadInputContext(c.stop.ctx, "")
		if err := c.ctxErr(); err != nil {
			return true, err
		}
		choice := strings.ToLower(input)
		if inputErr != nil || (choice != "" && choice != "y" && choice != "yes") {
			return true, c.rejectApproval(fmt.Errorf("refused files"), "refusing files")
		}
	} else {
		fmt.Fprintf(c.stderr(), "\rReceiving %s (%s) \n", fname, utils.ByteCountDecimal(totalSize))
	}
	if senderInfo.SenderApprovalRequired {
		c.awaitingSenderApproval = true
		c.mutex.Lock()
		c.Step2FileInfoTransferred = true
		c.mutex.Unlock()
		machID, _ := machineid.ID()
		request, err := json.Marshal(RemoteFileRequest{MachineID: machID, ApprovalOnly: true})
		if err != nil {
			return true, err
		}
		if err := c.sendControl(message.Message{Type: message.TypeRecipientReady, Bytes: request}); err != nil {
			return true, err
		}
		return false, nil
	}
	return c.acceptFileInfo()
}
func (c *Client) acceptFileInfo() (done bool, err error) {
	if c.Options.Stdout {
		if err := c.prepareStdout(); err != nil {
			return true, err
		}
	}
	if !c.Options.Stdout {
		if err := c.resolveCaseConflicts(); err != nil {
			return true, err
		}
		if err := c.validateReceiveDestinations(); err != nil {
			return true, err
		}
		if err := c.prepareArchiveStaging(); err != nil {
			return true, err
		}
	}
	fmt.Fprintf(c.stderr(), "\nReceiving (<-%s)\n", c.ExternalIPConnected)

	for i := range c.EmptyFoldersToTransfer {
		if err := c.createEmptyFolder(i); err != nil {
			return true, err
		}
	}
	// if no files are to be transferred, then we can end the file transfer process
	if len(c.FilesToTransfer) == 0 {
		c.Step3RecipientRequestFile = true
		c.Step4FileTransferred = true
		if err := c.sendControl(message.Message{Type: message.TypeFinished}); err != nil {
			return true, err
		}
		c.SuccessfulTransfer = true
		c.recipientFinishedLocally = true
		c.armFinishHandshakeWatchdog()
	}
	log.Debug(c.FilesToTransfer)
	c.mutex.Lock()
	c.Step2FileInfoTransferred = true
	c.mutex.Unlock()
	return
}

func (c *Client) processMessagePake(m message.Message) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if c.stop.gui {
				c.abortTransfer("panic: %v", r)
			} else {
				panic(r)
			}
		}
	}()
	log.Debug("received pake payload")

	var salt []byte
	if c.Options.IsSender {
		// initialize curve based on the recipient's choice
		log.Debugf("using curve %s", string(m.Bytes2))
		c.Pake, err = pake.InitCurve([]byte(c.Options.SharedSecret[5:]), 1, string(m.Bytes2))
		if err != nil {
			log.Error(err)
			return
		}

		// update the pake
		err = c.Pake.Update(m.Bytes)
		if err != nil {
			return
		}

		// generate salt and send it back to recipient
		log.Debug("generating salt")
		salt, err = generatePAKESalt(rand.Reader)
		if err != nil {
			log.Error(err)
			return err
		}
		log.Debug("sender sending pake+salt")
		err = c.sendControl(message.Message{
			Type:   message.TypePAKE,
			Bytes:  c.Pake.Bytes(),
			Bytes2: salt,
		})
	} else {
		err = c.Pake.Update(m.Bytes)
		if err != nil {
			return
		}
		salt = m.Bytes2
	}
	// generate key
	key, err := c.Pake.SessionKey()
	if err != nil {
		return err
	}
	c.Key, _, err = crypt.New(key, salt)
	if err != nil {
		return err
	}
	log.Debugf("generated key = %+x with salt %x", c.Key, salt)

	// Connect to the other ports of the server for transfer.
	host := c.Options.RelayAddress
	if host != "127.0.0.1" {
		host, _, err = net.SplitHostPort(host)
		if err != nil {
			return fmt.Errorf("bad relay address %s", c.Options.RelayAddress)
		}
	}
	if len(c.Options.RelayPorts) == 0 || len(c.Options.RelayPorts) >= len(c.conn) {
		return fmt.Errorf("invalid number of relay data ports: %d", len(c.Options.RelayPorts))
	}
	type connectionResult struct {
		index int
		conn  *comm.Comm
		err   error
	}
	results := make(chan connectionResult, len(c.Options.RelayPorts))
	var wg sync.WaitGroup
	wg.Add(len(c.Options.RelayPorts))
	for i := 0; i < len(c.Options.RelayPorts); i++ {
		log.Debugf("port: [%s]", c.Options.RelayPorts[i])
		go func(j int) {
			defer wg.Done()
			server := net.JoinHostPort(host, c.Options.RelayPorts[j])
			log.Debugf("connecting to %s", server)
			conn, _, _, connectErr := tcp.ConnectToTCPServerCtx(
				c.stop.ctx,
				server,
				c.Options.RelayPassword,
				fmt.Sprintf("%s-%d", c.Options.RoomName, j),
			)
			results <- connectionResult{index: j, conn: conn, err: connectErr}
			if connectErr != nil {
				return
			}
			log.Debugf("connected to %s", server)
		}(i)
	}
	wg.Wait()
	close(results)
	for result := range results {
		if result.err != nil {
			if err == nil {
				err = result.err
			}
			continue
		}
		c.conn[result.index+1] = result.conn
	}
	if err != nil {
		return err
	}
	if !c.Options.IsSender {
		c.receiveWG.Add(len(c.Options.RelayPorts))
		for i := range c.Options.RelayPorts {
			go func(i int) {
				defer c.receiveWG.Done()
				c.receiveData(i)
			}(i)
		}
	}
	if !c.Options.IsSender {
		log.Debug("sending external IP")
		err = c.sendControl(message.Message{
			Type:    message.TypeExternalIP,
			Message: c.ExternalIP,
			Bytes:   []byte(c.displayName()),
			Bytes2:  m.Bytes,
		})
	}
	return
}

func (c *Client) displayName() string {
	if c.Options.DisplayName != "" {
		return c.Options.DisplayName
	}
	if c.ExternalIP != "" {
		return c.ExternalIP
	}
	return c.Options.RelayAddress
}

func (c *Client) processExternalIP(m message.Message) (done bool, err error) {
	log.Debugf("received external IP: %+v", m)
	if c.Options.IsSender {
		err = c.sendControl(message.Message{
			Type:    message.TypeExternalIP,
			Message: c.ExternalIP,
			Bytes:   []byte(c.displayName()),
		})
		if err != nil {
			return true, err
		}
	}
	c.mutex.Lock()
	if c.ExternalIPConnected == "" {
		// it can be preset by the local relay
		if len(m.Bytes) > 0 {
			c.ExternalIPConnected = string(m.Bytes)
		} else {
			c.ExternalIPConnected = m.Message
		}
	}
	c.Step1ChannelSecured = true
	externalIPConnected := c.ExternalIPConnected
	c.mutex.Unlock()
	log.Debugf("connected as %s -> %s", c.ExternalIP, externalIPConnected)
	return
}

func (c *Client) senderApprovalMatches(machineID string) bool {
	return c.senderApproved && machineID != "" && c.senderApprovedMachineID == machineID
}

func (c *Client) processMessage(payload []byte) (done bool, err error) {
	m, err := message.Decode(c.Key, payload)
	if err != nil {
		err = fmt.Errorf("problem with decoding: %w", err)
		log.Debug(err)
		return
	}

	// only "pake" messages should be unencrypted
	// if a non-"pake" message is received unencrypted something
	// is weird
	if m.Type != message.TypePAKE && c.Key == nil {
		err = fmt.Errorf("unencrypted communication rejected")
		done = true
		return
	}

	switch m.Type {
	case message.TypeFinished:
		if c.Options.IsSender {
			if !c.Step2FileInfoTransferred || (c.Options.Ask && !c.senderApproved) {
				return true, fmt.Errorf("invalid transfer approval: receiver finished before approval")
			}
			if err := c.withReceiverHeartbeat(c.validateSourceFiles); err != nil {
				return true, err
			}
			err = c.sendControl(message.Message{Type: message.TypeFinished})
		} else if !c.recipientFinishedLocally {
			return true, fmt.Errorf("sender finished before the receiver completed")
		}
		if !c.Options.IsSender {
			c.commitDestinations()
		}
		done = true
		c.mutex.Lock()
		c.SuccessfulTransfer = true
		c.mutex.Unlock()
		return
	case message.TypePAKE:
		err = c.processMessagePake(m)
		if err != nil {
			err = fmt.Errorf("pake not successful: %w", err)
			log.Debug(err)
		}
	case message.TypeExternalIP:
		done, err = c.processExternalIP(m)
	case message.TypeError:
		log.Trace("Peer initiates interruption of my loops and goroutines")
		err = fmt.Errorf("peer error: %s", m.Message)
		c.recordTransferError(err)
		c.stop.Cancel()
		return true, err
	case message.TypeProgress:
		if c.Options.IsSender && m.Num > 0 {
			c.mutex.Lock()
			if c.bar != nil {
				c.bar.Add(m.Num)
			}
			c.TotalSent += int64(m.Num)
			c.mutex.Unlock()
		}
	case message.TypeFileInfo:
		done, err = c.processMessageFileInfo(m)
	case message.TypeApprovalAccepted:
		if c.Options.IsSender || !c.awaitingSenderApproval {
			return true, fmt.Errorf("unexpected sender approval acknowledgement")
		}
		c.awaitingSenderApproval = false
		done, err = c.acceptFileInfo()
	case message.TypeRecipientReady:
		remoteFile, requestErr := decodeRemoteFileRequest(m.Bytes)
		err = requestErr
		if err != nil {
			return
		}
		if remoteFile.ApprovalOnly {
			if !c.Options.IsSender || !c.Options.Ask || !c.Step2FileInfoTransferred || c.Step3RecipientRequestFile {
				return true, fmt.Errorf("invalid sender approval request")
			}
			if remoteFile.MachineID == "" {
				return true, fmt.Errorf("recipient machine identity is missing")
			}
			if c.senderApproved {
				if !c.senderApprovalMatches(remoteFile.MachineID) {
					return true, fmt.Errorf("sender approval belongs to another receiver")
				}
				if err := c.validateSourceFiles(); err != nil {
					return true, c.rejectApproval(err, "local file operation failed")
				}
				return false, c.sendControl(message.Message{Type: message.TypeApprovalAccepted})
			}
			writeTransferPreview(os.Stderr, c.approvalPreview, c.Options.SendingText, approvalPreviewWidth())
			fmt.Fprintf(os.Stderr, "Send to machine '%s'? (Y/n) ", previewText(remoteFile.MachineID, 56))
			input, inputErr := utils.ReadInputContext(c.stop.ctx, "")
			if err := c.ctxErr(); err != nil {
				return true, err
			}
			choice := strings.ToLower(input)
			if inputErr != nil || (choice != "" && choice != "y" && choice != "yes") {
				return true, c.rejectApproval(fmt.Errorf("refused files"), "refusing files")
			}
			if err := c.validateSourceFiles(); err != nil {
				return true, c.rejectApproval(err, "local file operation failed")
			}
			c.senderApproved = true
			c.senderApprovedMachineID = remoteFile.MachineID
			err = c.sendControl(message.Message{Type: message.TypeApprovalAccepted})
			if err != nil {
				c.senderApproved = false
				c.senderApprovedMachineID = ""
			}
			return false, err
		}
		if c.Options.Ask && !c.senderApprovalMatches(remoteFile.MachineID) {
			return true, fmt.Errorf("recipient requested files before sender approval")
		}
		if err := c.validateFileRequest(remoteFile); err != nil {
			return true, err
		}
		c.mutex.Lock()
		c.FilesToTransferCurrentNum = remoteFile.FilesToTransferCurrentNum
		c.CurrentFileChunkRanges = remoteFile.CurrentFileChunkRanges
		c.Step3RecipientRequestFile = true
		c.mutex.Unlock()
		log.Debugf("current file chunk ranges: %+v", remoteFile.CurrentFileChunkRanges)
	case message.TypeCloseSender:
		c.sendWG.Wait()
		c.mutex.Lock()
		if c.bar != nil {
			c.bar.Finish()
		}
		log.Debug("close-sender received...")
		c.Step4FileTransferred = false
		c.Step3RecipientRequestFile = false
		c.mutex.Unlock()
		log.Debug("sending close-recipient")
		err = c.sendControl(message.Message{Type: message.TypeCloseRecipient})
		c.armFinishHandshakeWatchdog()
	case message.TypeCloseRecipient:
		c.mutex.Lock()
		c.Step4FileTransferred = false
		c.Step3RecipientRequestFile = false
		c.mutex.Unlock()
	}
	if err != nil {
		log.Debugf("got error from processing message: %v", err)
		return
	}
	err = c.updateState()
	if err != nil {
		log.Debugf("got error from updating state: %v", err)
		return
	}
	return
}

func (c *Client) updateIfSenderChannelSecured() (err error) {
	if c.Options.IsSender && c.Step1ChannelSecured && !c.Step2FileInfoTransferred {
		var b []byte
		machID, _ := machineid.ID()
		c.approvalPreview = buildTransferPreview(c.FilesToTransfer, c.EmptyFoldersToTransfer, c.TotalNumberFolders)
		var packedPreview *transferPreview
		if c.approvalPreview.Archives > 0 {
			packedPreview = &c.approvalPreview
		}
		b, err = json.Marshal(SenderInfo{
			FilesToTransfer:        c.FilesToTransfer,
			EmptyFoldersToTransfer: c.EmptyFoldersToTransfer,
			MachineID:              machID,
			SenderApprovalRequired: c.Options.Ask,
			TotalNumberFolders:     c.TotalNumberFolders,
			SendingText:            c.Options.SendingText,
			NoCompress:             c.Options.NoCompress,
			HashAlgorithm:          c.Options.HashAlgorithm,
			Preview:                packedPreview,
		})
		if err != nil {
			log.Error(err)
			return
		}
		err = c.sendControl(message.Message{
			Type:  message.TypeFileInfo,
			Bytes: b,
		})
		if err != nil {
			return
		}

		c.mutex.Lock()
		c.Step2FileInfoTransferred = true
		c.mutex.Unlock()
	}
	return
}

func (c *Client) recipientInitializeFile(expected os.FileInfo) error {
	log.Debugf("working on file %d", c.FilesToTransferCurrentNum)
	fileInfo := c.FilesToTransfer[c.FilesToTransferCurrentNum]
	pathToFile := filepath.Join(fileInfo.FolderRemote, fileInfo.Name)
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()

	if err := c.validateReceiveFile(root, pathToFile); err != nil {
		return err
	}
	folderForFile, _ := filepath.Split(pathToFile)
	if folderForFile != "" && folderForFile != "." {
		if err := root.MkdirAll(folderForFile, os.ModePerm); err != nil {
			return &FileOperationError{Operation: "create directory", Path: folderForFile, Err: err}
		}
	}
	if err := utils.CheckDestinationSnapshot(root, pathToFile, expected); err != nil {
		return &FileOperationError{Operation: "inspect file", Path: pathToFile, Err: err}
	}
	overwrite := c.Options.Overwrite && !c.autoResumeAllowed(fileInfo)
	if expected != nil && expected.Mode()&os.ModeSymlink != 0 {
		if err := root.Remove(pathToFile); err != nil {
			return &FileOperationError{Operation: "remove existing symlink", Path: pathToFile, Err: err}
		}
		expected = nil
	}

	flags := os.O_WRONLY
	if expected == nil {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := root.OpenFile(pathToFile, flags, 0o666)
	if err != nil {
		return &FileOperationError{Operation: "open output file", Path: pathToFile, Err: err}
	}
	initialized := false
	defer func() {
		if !initialized {
			_ = file.Close()
		}
	}()
	stat, err := file.Stat()
	if err != nil {
		return &FileOperationError{Operation: "stat file", Path: pathToFile, Err: err}
	}
	if !stat.Mode().IsRegular() || (expected != nil && !utils.SameFileSnapshot(expected, stat)) {
		return &FileOperationError{Operation: "inspect file", Path: pathToFile, Err: fmt.Errorf("destination changed during transfer")}
	}
	if len(fileInfo.approvedDestinationHash) > 0 {
		if err := c.verifyApprovedDestination(root, pathToFile, expected, fileInfo.approvedDestinationHash); err != nil {
			return err
		}
		c.FilesToTransfer[c.FilesToTransferCurrentNum].approvedDestinationHash = nil
	}
	c.CurrentFileChunkRanges = []int64{}
	if expected == nil || overwrite || stat.Size() != fileInfo.Size {
		if overwrite {
			if err := file.Truncate(0); err != nil {
				return &FileOperationError{Operation: "truncate file", Path: pathToFile, Err: err}
			}
		}
		if err := file.Truncate(fileInfo.Size); err != nil {
			return &FileOperationError{Operation: "truncate file", Path: pathToFile, Err: err}
		}
	} else {
		existing, err := root.Open(pathToFile)
		if err != nil {
			return &FileOperationError{Operation: "read resume file", Path: pathToFile, Err: err}
		}
		existingInfo, statErr := existing.Stat()
		if statErr != nil || !utils.SameFileSnapshot(stat, existingInfo) {
			return &FileOperationError{Operation: "inspect resume file", Path: pathToFile, Err: errors.Join(fmt.Errorf("destination changed during transfer"), statErr, existing.Close())}
		}
		var ranges []int64
		rangeErr := c.withReceiverHeartbeat(func() error {
			var err error
			ranges, err = verifiedMissingRanges(c.stop.ctx, existing, fileInfo)
			return err
		})
		if err := errors.Join(rangeErr, existing.Close()); err != nil {
			return &FileOperationError{Operation: "verify resume file", Path: pathToFile, Err: err}
		}
		if err := utils.CheckDestinationSnapshot(root, pathToFile, stat); err != nil {
			return &FileOperationError{Operation: "inspect resume file", Path: pathToFile, Err: err}
		}
		c.CurrentFileChunkRanges = ranges
	}
	info, err := file.Stat()
	if err != nil {
		return &FileOperationError{Operation: "stat file", Path: pathToFile, Err: err}
	}
	c.CurrentFile = file
	c.Options.ResumeState.started(fileInfo, info)
	initialized = true
	return nil
}
func (c *Client) recipientGetFileReady(finished bool, expected os.FileInfo) (err error) {
	if finished {
		log.Debug("finished")
		if err := c.withReceiverHeartbeat(c.finalizeRecipient); err != nil {
			return err
		}
		err = c.sendControl(message.Message{
			Type: message.TypeFinished,
		})
		if err != nil {
			return
		}
		c.SuccessfulTransfer = true
		c.recipientFinishedLocally = true
		c.armFinishHandshakeWatchdog()
		return
	}

	err = c.recipientInitializeFile(expected)
	if err != nil {
		return
	}

	c.TotalSent = 0
	c.TotalChunksTransferred = 0
	c.receivedChunks = make(map[int64]struct{})
	c.receiveExpected = blocksFor(c.FilesToTransfer[c.FilesToTransferCurrentNum].Size, transferChunkSize)
	if len(c.CurrentFileChunkRanges) > 1 {
		c.receiveExpected = 0
		for j := 2; j < len(c.CurrentFileChunkRanges); j += 2 {
			c.receiveExpected += c.CurrentFileChunkRanges[j]
		}
	}
	c.CurrentFileIsClosed = false
	machID, _ := machineid.ID()
	bRequest, _ := json.Marshal(RemoteFileRequest{
		CurrentFileChunkRanges:    c.CurrentFileChunkRanges,
		FilesToTransferCurrentNum: c.FilesToTransferCurrentNum,
		MachineID:                 machID,
	})
	log.Debug("converting to chunk range")

	if !finished {
		// setup the progressbar
		c.setBar()
	}

	log.Debugf("sending recipient ready with %d chunks", c.receiveExpected)
	err = c.sendControl(message.Message{
		Type:  message.TypeRecipientReady,
		Bytes: bRequest,
	})
	if err != nil {
		return
	}
	c.stop.setIdleTimeout(60 * time.Second)
	c.stop.setIdleActive(true)
	c.Step3RecipientRequestFile = true
	return
}

func max(a int, b int) int {
	if a > b {
		return a
	}
	return b
}

func formatDescription(description string) string {
	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	width = max(20, width-60)
	if err != nil {
		return description
	}
	if len(description) > width {
		description = description[:(width-3)] + "..."
	}
	return description
}

// existingTargetMatchesPayload reports whether an existing path already holds the payload.
func existingTargetMatchesPayload(root *os.Root, pathToFile string, fileInfo FileInfo, existing os.FileInfo) bool {
	if fileInfo.Symlink != "" {
		if existing.Mode()&os.ModeSymlink == 0 {
			return false
		}
		target, err := root.Readlink(pathToFile)
		return err == nil && target == fileInfo.Symlink
	}
	return existing.Mode().IsRegular() && existing.Size() == 0
}
func (c *Client) createEmptyFileAndFinish(fileInfo FileInfo, i int, expected os.FileInfo) (err error) {
	log.Debugf("touching file with folder / name")
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	if err := c.validateReceiveFile(root, filepath.Join(fileInfo.FolderRemote, fileInfo.Name)); err != nil {
		return err
	}
	if err := root.MkdirAll(fileInfo.FolderRemote, os.ModePerm); err != nil {
		return &FileOperationError{Operation: "create directory", Path: fileInfo.FolderRemote, Err: err}
	}
	pathToFile := filepath.Join(fileInfo.FolderRemote, fileInfo.Name)
	if err := utils.CheckDestinationSnapshot(root, pathToFile, expected); err != nil {
		return &FileOperationError{Operation: "inspect file", Path: pathToFile, Err: err}
	}
	if err := c.verifyApprovedDestination(root, pathToFile, expected, fileInfo.approvedDestinationHash); err != nil {
		return err
	}
	c.FilesToTransfer[i].approvedDestinationHash = nil
	if expected != nil {
		if err := utils.ValidateExistingFileType(expected); err != nil {
			return &FileOperationError{Operation: "inspect file", Path: pathToFile, Err: err}
		}
		if err := root.Remove(pathToFile); err != nil {
			return &FileOperationError{Operation: "remove existing path", Path: pathToFile, Err: err}
		}
	}
	if fileInfo.Symlink != "" {
		log.Debug("creating symlink")
		if err := root.Symlink(fileInfo.Symlink, pathToFile); err != nil {
			return &FileOperationError{Operation: "create symlink", Path: pathToFile, Err: err}
		}
	} else {
		emptyFile, errCreate := root.OpenFile(pathToFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if errCreate != nil {
			return &FileOperationError{Operation: "create file", Path: pathToFile, Err: errCreate}
		}
		if err := c.fileOps.closeFile(emptyFile, pathToFile); err != nil {
			return err
		}
	}
	// setup the progressbar
	description := fmt.Sprintf("%-*s", c.longestFilename, c.FilesToTransfer[i].Name)
	if len(c.FilesToTransfer) == 1 {
		description = c.FilesToTransfer[i].Name
		// description = ""
	} else {
		description = " " + description
	}
	c.bar = progressbar.NewOptions64(1,
		progressbar.OptionOnCompletion(func() {
			c.fmtPrintUpdate()
		}),
		progressbar.OptionSetWidth(20),
		progressbar.OptionSetDescription(formatDescription(description)),
		progressbar.OptionSetRenderBlankState(true),
		progressbar.OptionShowBytes(true),
		progressbar.OptionShowCount(),
		progressbar.OptionSetWriter(c.stderr()),
		progressbar.OptionSetVisibility(!c.Options.SendingText),
	)
	c.bar.Finish()
	return
}

func (c *Client) updateIfRecipientHasFileInfo() (err error) {
	if c.Options.IsSender || c.recipientFinishedLocally || c.awaitingSenderApproval || !c.Step2FileInfoTransferred || c.Step3RecipientRequestFile {
		return
	}
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()

	finished := true
	var expected os.FileInfo
	for i, fileInfo := range c.FilesToTransfer {
		if c.fileFinished(i) {
			continue
		}
		if i < c.FilesToTransferCurrentNum {
			continue
		}
		log.Debugf("checking %+v", fileInfo)
		pathToFile := filepath.Join(fileInfo.FolderRemote, fileInfo.Name)
		recipientFileInfo, errRecipientFile := root.Lstat(pathToFile)
		if err := c.validateReceiveFile(root, pathToFile); err != nil {
			return err
		}
		if errRecipientFile == nil {
			if err := utils.ValidateExistingFileType(recipientFileInfo); err != nil {
				return &FileOperationError{Operation: "inspect file", Path: pathToFile, Err: err}
			}
		} else if !os.IsNotExist(errRecipientFile) {
			return &FileOperationError{Operation: "inspect file", Path: pathToFile, Err: errRecipientFile}
		}
		var errHash error
		var fileHash []byte
		if errRecipientFile == nil && recipientFileInfo.Mode().IsRegular() && (recipientFileInfo.Size() == fileInfo.Size || !c.Options.Overwrite) {
			if err := c.withReceiverHeartbeat(func() error {
				fileHash, errHash = c.stop.hashRootFile(root, pathToFile, c.Options.HashAlgorithm)
				return c.stop.ctx.Err()
			}); err != nil {
				return err
			}
		}
		if fileInfo.Size == 0 || fileInfo.Symlink != "" {
			if errRecipientFile == nil && existingTargetMatchesPayload(root, pathToFile, fileInfo, recipientFileInfo) {
				if err := c.markFileFinished(i, recipientFileInfo); err != nil {
					return err
				}
				c.numberOfTransferredFiles++
				continue
			}
			if errRecipientFile == nil && !c.Options.Overwrite {
				if !existingTargetMatchesPayload(root, pathToFile, fileInfo, recipientFileInfo) {
					log.Debug("asking to overwrite")
					shouldOverwrite := false
					prompted := false
					if c.autoResumeAllowed(fileInfo) {
						shouldOverwrite = true
					} else {
						prompted = true
						prompt := fmt.Sprintf("\nOverwrite '%s'? (y/N) (use --overwrite to omit) ", pathToFile)
						input, inputErr := c.readOverwriteInput(prompt)
						if err := c.ctxErr(); err != nil {
							return err
						}
						choice := strings.ToLower(input)
						shouldOverwrite = inputErr == nil && (choice == "y" || choice == "yes")
					}
					if !shouldOverwrite {
						fmt.Fprintf(c.stderr(), "Skipping '%s'\n", pathToFile)
						continue
					}
					if prompted && len(fileHash) > 0 {
						fileInfo.approvedDestinationHash = append([]byte(nil), fileHash...)
					}
				}
			}
			err = c.createEmptyFileAndFinish(fileInfo, i, recipientFileInfo)
			if err != nil {
				return
			}
			if err := c.markFileFinished(i, nil); err != nil {
				return err
			}
			c.numberOfTransferredFiles++
			continue
		}

		log.Debugf("%s %+x %+x %+v", fileInfo.Name, fileHash, fileInfo.Hash, errHash)
		if !bytes.Equal(fileHash, fileInfo.Hash) {
			log.Debugf("hashed %s to %x using %s", fileInfo.Name, fileHash, c.Options.HashAlgorithm)
			log.Debugf("hashes are not equal %x != %x", fileHash, fileInfo.Hash)
			if !c.Options.Overwrite && errRecipientFile == nil {
				// Only sender-provided block digests can establish which existing bytes are reusable.
				percentDone := float64(0)
				if recipientFileInfo.Mode().IsRegular() && recipientFileInfo.Size() == fileInfo.Size {
					if existing, openErr := root.Open(pathToFile); openErr == nil {
						var ranges []int64
						rangeErr := c.withReceiverHeartbeat(func() error {
							var err error
							ranges, err = verifiedMissingRanges(c.stop.ctx, existing, fileInfo)
							return err
						})
						existing.Close()
						if err := c.stop.ctx.Err(); err != nil {
							return err
						}
						if rangeErr == nil && len(ranges) > 1 {
							var missing int64
							for j := 2; j < len(ranges); j += 2 {
								missing += ranges[j]
							}
							percentDone = math.Max(0, 100-float64(missing)*float64(transferChunkSize)*100/float64(fileInfo.Size))
						}
					}
				}
				log.Debug("asking to overwrite")
				shouldResume := false
				prompted := false
				if c.autoResumeAllowed(fileInfo) {
					shouldResume = true
					fmt.Fprintf(c.stderr(), "\rResuming '%s' (%2.1f%%)\n", pathToFile, percentDone)
				} else {
					prompted = true
					prompt := fmt.Sprintf("\nOverwrite '%s'? (y/N) (use --overwrite to omit) ", pathToFile)
					if percentDone < 99 {
						prompt = fmt.Sprintf("\nResume '%s' (%2.1f%%)? (y/N)   (use --overwrite to omit) ", pathToFile, percentDone)
					}
					input, inputErr := c.readOverwriteInput(prompt)
					if err := c.ctxErr(); err != nil {
						return err
					}
					choice := strings.ToLower(input)
					shouldResume = inputErr == nil && (choice == "y" || choice == "yes")
				}
				if !shouldResume {
					fmt.Fprintf(c.stderr(), "Skipping '%s'\n", pathToFile)
					continue
				}
				if prompted && len(fileHash) > 0 {
					c.FilesToTransfer[i].approvedDestinationHash = append([]byte(nil), fileHash...)
				}
			}
		} else {
			if err := c.markFileFinished(i, recipientFileInfo); err != nil {
				return err
			}
			log.Debugf("hashes are equal %x == %x", fileHash, fileInfo.Hash)
		}
		if errHash != nil {
			log.Debug(errHash)
		}
		if errHash != nil || !bytes.Equal(fileHash, fileInfo.Hash) {
			finished = false
			expected = recipientFileInfo
			c.FilesToTransferCurrentNum = i
			c.numberOfTransferredFiles++
			newFolder, _ := filepath.Split(fileInfo.FolderRemote)
			if fileInfo.TempFile {
				newFolder = "./"
			}
			if newFolder != c.LastFolder && len(c.FilesToTransfer) > 0 && !c.Options.SendingText && newFolder != "./" {
				fmt.Fprintf(c.stderr(), "\r%s\n", newFolder)
			}
			c.LastFolder = newFolder
			break
		}
	}
	err = c.recipientGetFileReady(finished, expected)
	return
}
func (c *Client) fmtPrintUpdate() {
	c.finishedNum++
	if c.TotalNumberOfContents > 1 {
		fmt.Fprintf(c.stderr(), " %d/%d\n", c.finishedNum, c.TotalNumberOfContents)
	} else {
		fmt.Fprintf(c.stderr(), "\n")
	}
}

func (c *Client) updateState() (err error) {
	err = c.updateIfSenderChannelSecured()
	if err != nil {
		return
	}

	err = c.updateIfRecipientHasFileInfo()
	if err != nil {
		return
	}

	if c.Options.IsSender && c.Step3RecipientRequestFile && !c.Step4FileTransferred {
		log.Debug("start sending data!")
		c.stop.setIdleTimeout(60 * time.Second)
		c.stop.setIdleActive(true)

		if !c.firstSend {
			fmt.Fprintf(c.stderr(), "\nSending (->%s)\n", c.ExternalIPConnected)
			c.firstSend = true
			// if there are empty files, show them as already have been transferred now
			for i := range c.FilesToTransfer {
				if c.FilesToTransfer[i].Size == 0 {
					// setup the progressbar and takedown the progress bar for empty files
					description := fmt.Sprintf("%-*s", c.longestFilename, c.FilesToTransfer[i].Name)
					if len(c.FilesToTransfer) == 1 {
						description = c.FilesToTransfer[i].Name
						// description = ""
					}

					c.bar = progressbar.NewOptions64(1,
						progressbar.OptionOnCompletion(func() {
							c.fmtPrintUpdate()
						}),
						progressbar.OptionSetWidth(20),
						progressbar.OptionSetDescription(formatDescription(description)),
						progressbar.OptionSetRenderBlankState(true),
						progressbar.OptionShowBytes(true),
						progressbar.OptionShowCount(),
						progressbar.OptionSetWriter(c.stderr()),
						progressbar.OptionSetVisibility(!c.Options.SendingText),
					)
					c.bar.Finish()
				}
			}
		}
		c.Step4FileTransferred = true
		// setup the progressbar
		c.setBar()
		c.TotalSent = 0
		c.CurrentFileIsClosed = false
		log.Debug("beginning sending comms")
		pathToFile := filepath.Join(c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderSource, c.FilesToTransfer[c.FilesToTransferCurrentNum].Name)
		fileInfo := c.FilesToTransfer[c.FilesToTransferCurrentNum]
		if err := validateSourcePath(pathToFile, fileInfo); err != nil {
			return err
		}
		root, rootErr := openSourceRoot(fileInfo)
		if rootErr != nil {
			return rootErr
		}
		file, openErr := root.Open(fileInfo.Name)
		rootCloseErr := root.Close()
		if openErr != nil || rootCloseErr != nil {
			return &FileOperationError{Operation: "open source file", Path: pathToFile, Err: errors.Join(openErr, rootCloseErr)}
		}
		if err := validateOpenSource(file, fileInfo); err != nil {
			file.Close()
			return err
		}
		c.fread = file
		c.numfinished = 0
		c.sendWG.Add(len(c.Options.RelayPorts))
		for i := 0; i < len(c.Options.RelayPorts); i++ {
			log.Debugf("starting sending over comm %d", i)
			go c.sendData(i)
		}
	}
	return
}

func (c *Client) setBar() {
	description := fmt.Sprintf("%-*s", c.longestFilename, c.FilesToTransfer[c.FilesToTransferCurrentNum].Name)
	folder, _ := filepath.Split(c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderRemote)
	if folder == "./" {
		description = c.FilesToTransfer[c.FilesToTransferCurrentNum].Name
	} else if !c.Options.IsSender {
		description = " " + description
	}
	c.bar = progressbar.NewOptions64(
		c.FilesToTransfer[c.FilesToTransferCurrentNum].Size,
		progressbar.OptionOnCompletion(func() {
			c.fmtPrintUpdate()
		}),
		progressbar.OptionSetWidth(20),
		progressbar.OptionSetDescription(formatDescription(description)),
		progressbar.OptionSetRenderBlankState(true),
		progressbar.OptionShowBytes(true),
		progressbar.OptionShowCount(),
		progressbar.OptionSetWriter(c.stderr()),
		progressbar.OptionThrottle(100*time.Millisecond),
		progressbar.OptionSetVisibility(!c.Options.SendingText),
	)
	byteToDo := requestedBytes(c.FilesToTransfer[c.FilesToTransferCurrentNum].Size, c.CurrentFileChunkRanges)
	if byteToDo > 0 {
		bytesDone := c.FilesToTransfer[c.FilesToTransferCurrentNum].Size - byteToDo
		log.Debug(byteToDo)
		log.Debug(c.FilesToTransfer[c.FilesToTransferCurrentNum].Size)
		log.Debug(bytesDone)
		if bytesDone > 0 {
			c.bar.Add64(bytesDone)
		}
	}
}

func (c *Client) receiveData(i int) {
	defer func() {
		if r := recover(); r != nil {
			if c.stop.gui {
				c.abortTransfer("panic: %v", r)
			} else {
				panic(r)
			}
		}
	}()
	c.startProgressReporter()
	log.Tracef("%d receiving data", i)
	for {
		data, err := c.conn[i+1].Receive()
		if err != nil {
			break
		}
		c.stop.touch()
		if bytes.Equal(data, []byte{1}) {
			log.Trace("got ping")
			continue
		}

		data, err = crypt.Decrypt(data, c.Key)
		if err != nil {
			c.abortTransferWithProtocolError(fmt.Errorf("invalid data frame: decrypt: %w", err))
			return
		}
		if !c.Options.NoCompress {
			data, err = compress.DecompressLimited(data, models.TCP_BUFFER_SIZE/2+8)
			if err != nil {
				c.abortTransferWithProtocolError(fmt.Errorf("invalid data frame: %w", err))
				return
			}
		}
		if len(data) < 8 || len(data) > models.TCP_BUFFER_SIZE/2+8 {
			c.abortTransferWithProtocolError(fmt.Errorf("invalid data frame size: %d", len(data)))
			return
		}

		// get position
		var position uint64
		rbuf := bytes.NewReader(data[:8])
		err = binary.Read(rbuf, binary.LittleEndian, &position)
		if err != nil {
			panic(err)
		}
		positionInt64 := int64(position)

		c.mutex.Lock()
		if c.CurrentFileIsClosed || c.CurrentFile == nil {
			c.mutex.Unlock()
			continue
		}
		if err := c.ctxErr(); err != nil {
			c.CurrentFileIsClosed = true
			filePath := path.Join(c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderRemote, c.FilesToTransfer[c.FilesToTransferCurrentNum].Name)
			c.rememberPartialFile()
			closeErr := c.fileOps.closeFile(c.CurrentFile, filePath)
			c.CurrentFile = nil
			if closeErr != nil {
				c.mutex.Unlock()
				c.abortTransferWithError(closeErr)
				return
			}
			c.mutex.Unlock()
			log.Tracef("stopping: %v", err)
			log.Tracef("sending close-sender")
			if sendErr := c.sendControl(message.Message{
				Type: message.TypeCloseSender,
			}); sendErr != nil {
				log.Tracef("sending close-sender: %v", sendErr)
			}
			return
		}
		fileInfo := c.FilesToTransfer[c.FilesToTransferCurrentNum]
		filePath := path.Join(fileInfo.FolderRemote, fileInfo.Name)
		if positionInt64 < 0 || positionInt64%transferChunkSize != 0 || positionInt64 >= fileInfo.Size || int64(len(data)-8) != min(transferChunkSize, fileInfo.Size-positionInt64) {
			c.mutex.Unlock()
			c.abortTransferWithProtocolError(errors.New("invalid data chunk range"))
			return
		}
		if _, duplicate := c.receivedChunks[positionInt64]; duplicate {
			c.mutex.Unlock()
			continue
		}
		if writeErr := c.fileOps.writeChunk(c.CurrentFile, filePath, data[8:], positionInt64); writeErr != nil {
			c.CurrentFileIsClosed = true
			closeErr := c.fileOps.closeFile(c.CurrentFile, filePath)
			c.CurrentFile = nil
			if closeErr != nil {
				writeErr = errors.Join(writeErr, closeErr)
			}
			c.mutex.Unlock()
			c.abortTransferWithError(writeErr)
			return
		}
		c.receivedChunks[positionInt64] = struct{}{}
		bytesReceived := len(data[8:])
		c.bar.Add(bytesReceived)
		c.TotalSent += int64(bytesReceived)
		c.TotalChunksTransferred++
		c.reportProgress(int64(bytesReceived))

		if !c.CurrentFileIsClosed && int64(c.TotalChunksTransferred) == c.receiveExpected {
			c.stop.setIdleActive(false)
			c.CurrentFileIsClosed = true
			log.Debug("finished receiving!")
			opened, statErr := c.CurrentFile.Stat()
			closeErr := errors.Join(statErr, c.fileOps.closeFile(c.CurrentFile, filePath))
			c.CurrentFile = nil
			if closeErr != nil {
				c.mutex.Unlock()
				c.abortTransferWithError(closeErr)
				return
			}
			index := c.FilesToTransferCurrentNum
			c.mutex.Unlock()
			root, rootErr := c.receiveRoot()
			if rootErr != nil {
				c.abortTransferWithError(&FileOperationError{Operation: "open output directory", Path: ".", Err: rootErr})
				return
			}
			snapshot, statErr := root.Lstat(filePath)
			rootCloseErr := root.Close()
			if statErr != nil || rootCloseErr != nil || !os.SameFile(opened, snapshot) || !snapshot.Mode().IsRegular() || snapshot.Size() != fileInfo.Size {
				c.abortTransferWithError(&FileOperationError{Operation: "inspect completed file", Path: filePath, Err: errors.Join(fmt.Errorf("destination changed during transfer"), statErr, rootCloseErr)})
				return
			}
			if verifyErr := c.withReceiverHeartbeat(func() error {
				return c.verifyReceivedFile(filePath, fileInfo)
			}); verifyErr != nil {
				var fileErr *FileOperationError
				if errors.As(verifyErr, &fileErr) {
					c.abortTransferWithError(verifyErr)
				} else {
					c.recordTransferError(verifyErr)
					c.abortTransfer("file verification interrupted: %v", verifyErr)
				}
				return
			}
			if err := c.markFileFinished(index, snapshot); err != nil {
				c.abortTransferWithError(err)
				return
			}
			c.Options.ResumeState.finished(fileInfo)
			log.Debug("sending close-sender")
			c.flushProgress()
			err = c.sendControl(message.Message{
				Type: message.TypeCloseSender,
			})
			if err != nil {
				c.abortTransfer("failed to notify sender that file is complete: %v", err)
				return
			}
			c.armFinishHandshakeWatchdog()
			continue
		}
		c.mutex.Unlock()
	}
}

func (c *Client) sendData(i int) {
	defer c.sendWG.Done()
	defer func() {
		if r := recover(); r != nil {
			if c.stop.gui {
				c.abortTransfer("panic: %v", r)
			} else {
				panic(r)
			}
		}
		log.Debugf("finished with %d", i)
		c.mutex.Lock()
		c.numfinished++
		closeFile := c.numfinished == len(c.Options.RelayPorts)
		file := c.fread
		c.mutex.Unlock()
		if closeFile && file != nil {
			log.Debug("closing file")
			if err := file.Close(); err != nil {
				log.Errorf("error closing file: %v", err)
			}
		}
	}()

	file := c.fread
	info := c.FilesToTransfer[c.FilesToTransferCurrentNum]
	step := transferChunkSize * int64(len(c.Options.RelayPorts))
	for offset := int64(i) * transferChunkSize; offset < info.Size; offset += step {
		if err := c.ctxErr(); err != nil {
			return
		}
		if !chunkRequested(c.CurrentFileChunkRanges, offset) {
			continue
		}
		length := min(transferChunkSize, info.Size-offset)
		data := make([]byte, 8+int(length))
		binary.LittleEndian.PutUint64(data[:8], uint64(offset))
		if n, err := file.ReadAt(data[8:], offset); err != nil || int64(n) != length {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			c.abortTransferWithError(&FileOperationError{Operation: "read source file", Path: file.Name(), Err: fmt.Errorf("source file changed or unreadable: %w", err)})
			return
		}
		if c.limiter != nil {
			if err := c.waitForUploadBudget(i, int(length)); err != nil {
				if c.ctxErr() == nil {
					c.recordTransferError(err)
					c.abortTransfer("upload interrupted: %v", err)
				}
				return
			}
		}
		if !c.Options.NoCompress {
			data = compress.Compress(data)
		}
		packet, err := crypt.Encrypt(data, c.Key)
		if err != nil {
			c.recordTransferError(err)
			c.abortTransfer("encrypt source data: %v", err)
			return
		}
		if err := c.conn[i+1].Send(packet); err != nil {
			c.recordTransferError(err)
			c.abortTransfer("send source data: %v", err)
			return
		}
		c.stop.touch()
	}
	if err := validateOpenSource(file, info); err != nil {
		c.abortTransferWithError(err)
	}
}

// isExecutableInPath checks for the availability of an executable
func isExecutableInPath(executableName string) bool {
	_, err := exec.LookPath(executableName)
	return err == nil
}

// copyToClipboard tries to send the code to the operating system clipboard
func copyToClipboard(str string, quiet bool, extendedClipboard bool) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	// Windows should always have clip.exe in PATH by default
	case "windows":
		cmd = exec.Command("clip")
	// MacOS uses pbcopy
	case "darwin":
		cmd = exec.Command("pbcopy")
	// These Unix-like systems are likely using Xorg(with xclip or xsel) or Wayland(with wl-copy or waycopy)
	case "linux", "android", "hurd", "freebsd", "openbsd", "netbsd", "dragonfly", "solaris", "illumos", "plan9":
		if os.Getenv("XDG_SESSION_TYPE") == "wayland" { // Wayland running
			if isExecutableInPath("wl-copy") {
				cmd = exec.Command("wl-copy")
			} else if isExecutableInPath("waycopy") {
				cmd = exec.Command("waycopy")
			}
		} else if os.Getenv("XDG_SESSION_TYPE") == "x11" || os.Getenv("XDG_SESSION_TYPE") == "xorg" { // Xorg running
			if isExecutableInPath("xclip") {
				cmd = exec.Command("xclip", "-selection", "clipboard")
			}
		} else if isExecutableInPath("xsel") {
			cmd = exec.Command("xsel", "-b")
		} else if isExecutableInPath("termux-clipboard-set") {
			cmd = exec.Command("termux-clipboard-set")
		}
	default:
		return
	}
	// Nothing has been found
	if cmd == nil {
		return
	}
	// Sending stdin into the available clipboard program
	cmd.Stdin = bytes.NewReader([]byte(str))
	if err := cmd.Run(); err != nil {
		log.Debugf("error copying to clipboard: %v", err)
		return
	}
	if !quiet {
		if extendedClipboard {
			fmt.Fprintf(os.Stderr, "Command copied to clipboard!\n")
		} else {
			fmt.Fprintf(os.Stderr, "Code copied to clipboard!\n")
		}
	}
}
