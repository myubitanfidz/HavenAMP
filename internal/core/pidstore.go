package core

import (
    "encoding/json"
    "errors"
    "fmt"
    "os"
    "sync"
    "time"
)

// PIDRecord menyimpan jejak proses yang dijalankan oleh HavenAMP agar bisa dilacak
// ulang dan dibersihkan jika aplikasi tertutup paksa.
type PIDRecord struct {
    ID             string    `json:"id"`
    PID            int       `json:"pid"`
    ExecutableName string    `json:"executableName"`
    StartedAt      time.Time `json:"startedAt"`
}

type pidStoreFile struct {
    Processes map[string]PIDRecord `json:"processes"`
}

// PIDStore mengelola baca-tulis daftar PID secara aman terhadap konkurensi
// dan mencegah file JSON rusak dengan pola tulis-sementara lalu rename.
type PIDStore struct {
    mu       sync.Mutex
    filePath string
    records  map[string]PIDRecord
}

// NewPIDStore memuat data PID dari filePath jika sudah ada, atau memulai
// penyimpanan kosong apabila file belum terbentuk.
func NewPIDStore(filePath string) (*PIDStore, error) {
    if filePath == "" {
        return nil, errors.New("path file PIDStore tidak boleh kosong")
    }

    store := &PIDStore{
        filePath: filePath,
        records:  make(map[string]PIDRecord),
    }

    if err := store.load(); err != nil {
        return nil, err
    }

    return store, nil
}

// Set menyimpan atau memperbarui catatan PID untuk sebuah ID proses.
func (s *PIDStore) Set(record PIDRecord) error {
    return s.SetBatch([]PIDRecord{record})
}

// SetBatch menyimpan atau memperbarui banyak catatan PID sekaligus dalam satu penulisan atomik.
func (s *PIDStore) SetBatch(records []PIDRecord) error {
    if len(records) == 0 {
        return nil
    }
    for _, record := range records {
        if record.ID == "" || record.PID <= 0 {
            return errors.New("ID proses dan PID harus bernilai valid")
        }
    }

    s.mu.Lock()
    defer s.mu.Unlock()

    for _, record := range records {
        s.records[record.ID] = record
    }
    return s.saveLocked()
}

// Get mengembalikan catatan PID berdasarkan ID proses.
func (s *PIDStore) Get(id string) (PIDRecord, bool) {
    s.mu.Lock()
    defer s.mu.Unlock()

    rec, exists := s.records[id]
    return rec, exists
}

// All mengembalikan salinan seluruh catatan PID yang tersimpan.
func (s *PIDStore) All() []PIDRecord {
    s.mu.Lock()
    defer s.mu.Unlock()

    result := make([]PIDRecord, 0, len(s.records))
    for _, rec := range s.records {
        result = append(result, rec)
    }
    return result
}

// DeleteIfPID hanya menghapus catatan apabila PID yang tersimpan cocok.
// Penjagaan ini mencegah goroutine proses lama menghapus PID proses baru saat restart cepat.
func (s *PIDStore) DeleteIfPID(id string, pid int) error {
    s.mu.Lock()
    defer s.mu.Unlock()

    existing, exists := s.records[id]
    if !exists || existing.PID != pid {
        return nil
    }

    delete(s.records, id)
    return s.saveLocked()
}

func (s *PIDStore) load() error {
    raw, err := os.ReadFile(s.filePath)
    if err != nil {
        if errors.Is(err, os.ErrNotExist) {
            return nil
        }
        return fmt.Errorf("gagal membaca file PIDStore %s: %w", s.filePath, err)
    }

    if len(raw) == 0 {
        return nil
    }

    var parsed pidStoreFile
    if err := json.Unmarshal(raw, &parsed); err != nil {
        return fmt.Errorf("format JSON PIDStore %s rusak: %w", s.filePath, err)
    }

    if parsed.Processes != nil {
        s.records = parsed.Processes
    }
    return nil
}

func (s *PIDStore) saveLocked() error {
    payload, err := json.MarshalIndent(pidStoreFile{Processes: s.records}, "", "  ")
    if err != nil {
        return fmt.Errorf("gagal menyusun JSON PIDStore: %w", err)
    }
    if err := WriteFileAtomic(s.filePath, payload, 0o644); err != nil {
        return fmt.Errorf("gagal mengganti file PIDStore secara atomik: %w", err)
    }
    return nil
}