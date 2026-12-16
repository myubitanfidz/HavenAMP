import { memo, useCallback, useEffect, useState } from "react";
import {
  filterUserDatabases,
  formatSnapshotSize,
  formatSnapshotTimestamp,
  parseSnapshotFileName,
} from "../lib/dbBackupHelpers";
import {
  createDatabaseSnapshot,
  deleteDatabaseSnapshot,
  formatError,
  listDatabaseSnapshots,
  listUserDatabases,
  restoreDatabaseFromSnapshot,
  selectAndRestoreDatabaseFile,
} from "../lib/wailsBridge";
import type { DatabaseSnapshotInfo } from "../types/dbbackup";

interface DatabaseSnapshotCardProps {
  mysqlRunning: boolean;
  refreshToken?: number;
  onDatabaseMutated: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const DatabaseSnapshotCard = memo(function DatabaseSnapshotCard({
  mysqlRunning,
  refreshToken = 0,
  onDatabaseMutated,
  onNotify,
}: DatabaseSnapshotCardProps) {
  const [userDatabases, setUserDatabases] = useState<string[]>([]);
  const [snapshots, setSnapshots] = useState<DatabaseSnapshotInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyLabel, setBusyLabel] = useState<string | null>(null);
  const [statusMessage, setStatusMessage] = useState<{
    tone: "ok" | "err";
    text: string;
  } | null>(null);
  const [pendingRestore, setPendingRestore] = useState<DatabaseSnapshotInfo | null>(null);
  const [confirmDeleteFile, setConfirmDeleteFile] = useState<string | null>(null);

  const loadSnapshotState = useCallback(async () => {
    try {
      const [snapList, dbList] = await Promise.all([
        listDatabaseSnapshots(),
        mysqlRunning ? listUserDatabases() : Promise.resolve([]),
      ]);
      setSnapshots(snapList);
      setUserDatabases(filterUserDatabases(dbList));
    } catch (err) {
      const msg = formatError(err);
      setStatusMessage({ tone: "err", text: msg });
      onNotify("err", msg);
    } finally {
      setLoading(false);
    }
  }, [mysqlRunning, onNotify]);

  useEffect(() => {
    void loadSnapshotState();
  }, [loadSnapshotState, refreshToken]);

  const handleQuickSnapshot = async (dbName: string) => {
    setBusyLabel(`Membuat snapshot ${dbName}.sql.gz...`);
    setStatusMessage(null);
    setPendingRestore(null);
    setConfirmDeleteFile(null);
    try {
      const info = await createDatabaseSnapshot(dbName);
      await loadSnapshotState();
      const msg = `Snapshot ${info.fileName} (${formatSnapshotSize(info.sizeBytes)}) berhasil dibuat.`;
      setStatusMessage({ tone: "ok", text: msg });
      onNotify("ok", msg);
    } catch (err) {
      const msg = formatError(err);
      setStatusMessage({ tone: "err", text: msg });
      onNotify("err", msg);
    } finally {
      setBusyLabel(null);
    }
  };

  const handleRestoreFromFile = async (dbName: string) => {
    setBusyLabel(`Menjalankan restore aman ke ${dbName}...`);
    setStatusMessage(null);
    setPendingRestore(null);
    setConfirmDeleteFile(null);
    try {
      const res = await selectAndRestoreDatabaseFile(dbName);
      if (res.cancelled) {
        return;
      }
      await loadSnapshotState();
      await onDatabaseMutated();
      setStatusMessage({ tone: "ok", text: res.message });
      onNotify("ok", res.message);
    } catch (err) {
      const msg = formatError(err);
      setStatusMessage({ tone: "err", text: msg });
      onNotify("err", msg);
    } finally {
      setBusyLabel(null);
    }
  };

  const handleConfirmRestoreSnapshot = async () => {
    if (!pendingRestore) {
      return;
    }
    const targetSnap = pendingRestore;
    const targetDB =
      targetSnap.dbName || parseSnapshotFileName(targetSnap.fileName)?.dbName || "";
    if (!targetDB) {
      const msg = `Nama database tujuan tidak dapat dikenali dari ${targetSnap.fileName}.`;
      setStatusMessage({ tone: "err", text: msg });
      onNotify("err", msg);
      return;
    }

    setBusyLabel(`Membuat backup pre-restore & merestore ${targetDB}...`);
    setStatusMessage(null);
    setPendingRestore(null);
    try {
      const res = await restoreDatabaseFromSnapshot(targetSnap.fileName, targetDB);
      await loadSnapshotState();
      await onDatabaseMutated();
      setStatusMessage({ tone: "ok", text: res.message });
      onNotify("ok", res.message);
    } catch (err) {
      const msg = formatError(err);
      setStatusMessage({ tone: "err", text: msg });
      onNotify("err", msg);
    } finally {
      setBusyLabel(null);
    }
  };

  const handleDeleteSnapshot = async (fileName: string) => {
    if (confirmDeleteFile !== fileName) {
      setConfirmDeleteFile(fileName);
      setPendingRestore(null);
      return;
    }
    setBusyLabel(`Menghapus snapshot ${fileName}...`);
    setStatusMessage(null);
    setConfirmDeleteFile(null);
    try {
      await deleteDatabaseSnapshot(fileName);
      await loadSnapshotState();
      const msg = `Snapshot ${fileName} berhasil dihapus.`;
      setStatusMessage({ tone: "ok", text: msg });
      onNotify("ok", msg);
    } catch (err) {
      const msg = formatError(err);
      setStatusMessage({ tone: "err", text: msg });
      onNotify("err", msg);
    } finally {
      setBusyLabel(null);
    }
  };

  const isBusy = busyLabel !== null;

  return (
    <section className="panel db-snap-panel" aria-label="Snapshot & Restore Aman Database">
      <div className="panel-header">
        <div>
          <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
            <h3 className="panel-title">Snapshot (.sql.gz) &amp; Restore Aman</h3>
            <span className="pill pill-muted mono">{snapshots.length}</span>
          </div>
          <p className="panel-subtitle">
            Ekspor terkompresi atomik ke <span className="mono">runtime/data/snapshots</span>{" "}
            dengan proteksi wajib <span className="mono">Auto Pre-Restore</span> sebelum menimpa
            database aktif.
          </p>
        </div>

        <button
          type="button"
          className="btn btn-sm btn-ghost"
          disabled={isBusy}
          onClick={() => void loadSnapshotState()}
        >
          Muat Ulang
        </button>
      </div>

      <div className="panel-body db-snap-body">
        {busyLabel ? (
          <div className="notice notice-info db-snap-progress" role="status" aria-live="polite">
            <span className="diag-spinner" aria-hidden="true" />
            <span>{busyLabel}</span>
          </div>
        ) : null}

        {statusMessage ? (
          <div
            className={`notice ${statusMessage.tone === "ok" ? "notice-info" : "notice-err"}`}
            role={statusMessage.tone === "err" ? "alert" : "status"}
          >
            <span>{statusMessage.text}</span>
          </div>
        ) : null}

        {pendingRestore ? (
          <div className="notice notice-warn db-snap-confirm" role="alertdialog">
            <div className="db-snap-confirm-text">
              <strong>Konfirmasi Restore Aman:</strong> Database{" "}
              <span className="mono">{pendingRestore.dbName}</span> akan ditimpa menggunakan{" "}
              <span className="mono">{pendingRestore.fileName}</span>. Sistem akan membuat
              cadangan otomatis <span className="mono">Auto Pre-Restore</span> terlebih dahulu
              dan membatalkan restore seketika bila pencadangan otomatis gagal.
            </div>
            <div className="btn-row">
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={isBusy || !mysqlRunning}
                onClick={() => void handleConfirmRestoreSnapshot()}
              >
                Lanjutkan Restore Aman
              </button>
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                disabled={isBusy}
                onClick={() => setPendingRestore(null)}
              >
                Batal
              </button>
            </div>
          </div>
        ) : null}

        <div className="db-snap-section">
          <div className="db-snap-section-head">
            <span className="db-snap-section-title">Database Aktif</span>
            <span className="subtle">
              {mysqlRunning ? `${userDatabases.length} database pengguna` : "Layanan database berhenti"}
            </span>
          </div>

          {!mysqlRunning ? (
            <div className="empty-state">
              Nyalakan MySQL/MariaDB untuk membuat snapshot <span className="mono">.sql.gz</span>{" "}
              atau menjalankan restore database.
            </div>
          ) : loading && userDatabases.length === 0 ? (
            <div className="rc-placeholder">Memuat daftar database aktif...</div>
          ) : userDatabases.length === 0 ? (
            <div className="empty-state">Belum ada database pengguna yang aktif.</div>
          ) : (
            <div className="db-snap-list">
              {userDatabases.map((dbName) => (
                <div key={dbName} className="db-snap-row">
                  <div className="db-snap-row-meta">
                    <span className="mono db-snap-db-name">{dbName}</span>
                  </div>
                  <div className="btn-row">
                    <button
                      type="button"
                      className="btn btn-xs btn-primary"
                      disabled={isBusy}
                      onClick={() => void handleQuickSnapshot(dbName)}
                    >
                      Snapshot (.sql.gz)
                    </button>
                    <button
                      type="button"
                      className="btn btn-xs btn-ghost"
                      disabled={isBusy}
                      onClick={() => void handleRestoreFromFile(dbName)}
                    >
                      Restore dari File...
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="db-snap-section">
          <div className="db-snap-section-head">
            <span className="db-snap-section-title">Riwayat Snapshot</span>
            <span className="subtle">{snapshots.length} arsip tersimpan</span>
          </div>

          {snapshots.length === 0 ? (
            <div className="empty-state">
              Belum ada arsip snapshot <span className="mono">.sql.gz</span> tersimpan.
            </div>
          ) : (
            <div className="db-snap-list">
              {snapshots.map((snap) => {
                const parsed = parseSnapshotFileName(snap.fileName);
                const dbLabel = snap.dbName || parsed?.dbName || "-";
                const isPreRestore =
                  snap.kind === "pre-restore" || parsed?.kind === "pre-restore";

                return (
                  <div key={snap.fileName} className="db-snap-row">
                    <div className="db-snap-history-meta">
                      <div className="db-snap-history-top">
                        <span className="mono db-snap-db-name">{dbLabel}</span>
                        {isPreRestore ? (
                          <span className="pill pill-round pill-warn">Auto Pre-Restore</span>
                        ) : (
                          <span className="pill pill-round pill-muted">Manual</span>
                        )}
                        <span className="mono subtle db-snap-size">
                          {formatSnapshotSize(snap.sizeBytes)}
                        </span>
                        <span className="mono subtle db-snap-time">
                          {formatSnapshotTimestamp(snap.createdAt)}
                        </span>
                      </div>
                      <div className="mono subtle db-snap-filename" title={snap.fileName}>
                        {snap.fileName}
                      </div>
                    </div>

                    <div className="btn-row">
                      <button
                        type="button"
                        className="btn btn-xs btn-ghost"
                        disabled={isBusy || !mysqlRunning}
                        onClick={() => {
                          setConfirmDeleteFile(null);
                          setPendingRestore(snap);
                        }}
                      >
                        Restore
                      </button>
                      {confirmDeleteFile === snap.fileName ? (
                        <>
                          <button
                            type="button"
                            className="btn btn-xs btn-danger-ghost"
                            disabled={isBusy}
                            onClick={() => void handleDeleteSnapshot(snap.fileName)}
                          >
                            Konfirmasi Hapus
                          </button>
                          <button
                            type="button"
                            className="btn btn-xs btn-ghost"
                            disabled={isBusy}
                            onClick={() => setConfirmDeleteFile(null)}
                          >
                            Batal
                          </button>
                        </>
                      ) : (
                        <button
                          type="button"
                          className="btn btn-xs btn-danger-ghost"
                          disabled={isBusy}
                          onClick={() => void handleDeleteSnapshot(snap.fileName)}
                        >
                          Hapus
                        </button>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </section>
  );
});
