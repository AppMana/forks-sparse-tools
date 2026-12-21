package rest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/longhorn/sparse-tools/sparse"
)

type noopSyncOps struct{}

func (noopSyncOps) UpdateSyncFileProgress(int64) {}

type trackingFileIo struct {
	sparse.FileIoProcessor
	usedOwnFiemap bool
}

func (t *trackingFileIo) GetFieMap() *sparse.FiemapFile {
	t.usedOwnFiemap = true
	return t.FileIoProcessor.GetFieMap()
}

func TestDoSendHoleUsesProcessorFiemap(t *testing.T) {
	p := filepath.Join(t.TempDir(), "backing.tmp")
	f, err := sparse.NewBufferedFileIoProcessor(p, os.O_RDWR, 0666, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(65536); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, 8192), 0); err != nil {
		t.Fatal(err)
	}

	tf := &trackingFileIo{FileIoProcessor: f}
	srv := &SyncServer{
		filePath:    p,
		fileIo:      tf,
		syncFileOps: noopSyncOps{},
	}

	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/v1-ssync?begin=%d&end=%d", 4096, 8192), nil)
	rec := httptest.NewRecorder()
	srv.sendHole(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sendHole failed with %d: %s", rec.Code, rec.Body.String())
	}
	if !tf.usedOwnFiemap {
		t.Fatalf("expected doSendHole to use server.fileIo.GetFieMap(), not construct a fresh layer FiemapFile")
	}
}

func TestGetRecordedMetadataNotFoundUsesOsIsNotExist(t *testing.T) {
	p := filepath.Join(t.TempDir(), "backing.tmp")
	srv := &SyncServer{filePath: p, syncFileOps: noopSyncOps{}}
	req := httptest.NewRequest(http.MethodGet, "/v1-ssync", nil)
	rec := httptest.NewRecorder()
	srv.getRecordedMetadata(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 NotFound when checksum metadata file does not exist, got %d", rec.Code)
	}
}
