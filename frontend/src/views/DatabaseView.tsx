import { Fragment, memo, useCallback, useEffect, useRef, useState } from "react";
import { DatabaseSnapshotCard } from "../components/DatabaseSnapshotCard";
import {
  isSystemDatabase,
  suggestCloneDatabaseName,
  validateCloneTargetName,
} from "../lib/dbBackupHelpers";
import {
  calculateProgressPercent,
  extractWindowsFileName,
  formatByteSize,
} from "../lib/importLogHelpers";
import {
  cancelDatabaseImport,
  duplicateDatabase,
  formatError,
  getDatabaseImportStatus,
  havenampApi,
  importDatabaseSQL,
  pickSQLDumpFile,
} from "../lib/wailsBridge";
import type { DatabaseImportStatus, DatabaseInfo, DatabaseOverview } from "../types/havenamp";
import "../styles/database.css";

interface DatabaseViewProps {
  windowVisible?: boolean;
  droppedSQLPath: string | null;
  onConsumeSQLDrop: () => void;
  onRefreshDashboard: () => Promise<void>;
  onAdminerStatusChange?: (available: boolean) => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

const IMPORT_POLL_VISIBLE_MS = 500;
const IMPORT_POLL_HIDDEN_MS = 2000;

export const DatabaseView = memo(function DatabaseView({
  windowVisible = true,
  droppedSQLPath,
  onConsumeSQLDrop,
  onRefreshDashboard,
  onAdminerStatusChange,
  onNotify,
}: DatabaseViewProps) {
  const [info, setInfo] = useState<DatabaseOverview | null>(null);
  const [databases, setDatabases] = useState<DatabaseInfo[]>([]);
  const [newDBName, setNewDBName] = useState("");
  const [pendingSQLPath, setPendingSQLPath] = useState<string | null>(null);
  const [importTargetDB, setImportTargetDB] = useState("");
  const [confirmDropDB, setConfirmDropDB] = useState<string | null>(null);
  const [cloneSourceDB, setCloneSourceDB] = useState<string | null>(null);
  const [cloneTargetName, setCloneTargetName] = useState("");
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [snapshotRefreshToken, setSnapshotRefreshToken] = useState(0);
  const [importStatus, setImportStatus] = useState<DatabaseImportStatus | null>(null);
  const [cancelPending, setCancelPending] = useState(false);

  const mountedRef = useRef(true);
  const windowVisibleRef = useRef(windowVisible);
  const pollTimerRef = useRef<number | null>(null);
  const pollGenRef = useRef(0);
  const activePollRef = useRef<{ gen: number; notifyOnDone: boolean } | null>(null);
  const importInFlightRef = useRef(false);

  const stopImportPolling = useCallback(() => {
    pollGenRef.current += 1;
    activePollRef.current = null;
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  const loadData = useCallback(async () => {
    try {
      const [overview, listResult] = await Promise.all([
        havenampApi.GetDatabaseInfo(),
        havenampApi.ListDatabases().then(
          (items) => ({ ok: true as const, items }),
          (err) => ({ ok: false as const, err })
        ),
      ]);
      setInfo(overview);
      onAdminerStatusChange?.(overview.adminerAvailable);

      if (overview.mysql.running) {
        if (!listResult.ok) {
          throw listResult.err;
        }
        const list = listResult.items;
        setDatabases(list);
        setImportTargetDB((current) => {
          if (current && list.some((d) => d.name === current)) {
            return current;
          }
          return list[0]?.name ?? "";
        });
      } else {
        setDatabases([]);
      }
      setSnapshotRefreshToken((t) => t + 1);
    } catch (err) {
      onNotify("err", formatError(err));
    }
  }, [onAdminerStatusChange, onNotify]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const startImportPolling = useCallback(
    (activeGen: number, notifyOnDone: boolean) => {
      activePollRef.current = { gen: activeGen, notifyOnDone };
      let inFlight = false;

      const scheduleNext = () => {
        if (!mountedRef.current || pollGenRef.current !== activeGen) {
          return;
        }
        if (pollTimerRef.current !== null) {
          window.clearTimeout(pollTimerRef.current);
        }
        const delayMs = windowVisibleRef.current
          ? IMPORT_POLL_VISIBLE_MS
          : IMPORT_POLL_HIDDEN_MS;
        pollTimerRef.current = window.setTimeout(pollOnce, delayMs);
      };

      const pollOnce = () => {
        pollTimerRef.current = null;
        if (inFlight || !mountedRef.current || pollGenRef.current !== activeGen) {
          return;
        }
        inFlight = true;
        void getDatabaseImportStatus()
          .then((status) => {
            if (!mountedRef.current || pollGenRef.current !== activeGen) {
              return;
            }
            if (status.running) {
              setImportStatus(status);
              scheduleNext();
              return;
            }
            stopImportPolling();
            setImportStatus(null);
            setCancelPending(false);
            if (notifyOnDone) {
              void loadData();
              if (status.cancelled) {
                onNotify("warn", "Impor SQL dibatalkan.");
              } else if (status.error) {
                onNotify("err", status.error);
              } else if (status.completed) {
                const target = status.database ? ` ke database ${status.database}` : "";
                onNotify("ok", `Impor SQL${target} berhasil.`);
              }
            }
          })
          .catch(() => {
            // Keep polling active import; transient status read errors resolve on next tick.
            scheduleNext();
          })
          .finally(() => {
            inFlight = false;
          });
      };

      scheduleNext();
    },
    [loadData, onNotify, stopImportPolling]
  );

  useEffect(() => {
    const prevVisible = windowVisibleRef.current;
    windowVisibleRef.current = windowVisible;
    const active = activePollRef.current;
    if (prevVisible !== windowVisible && active && pollGenRef.current === active.gen) {
      if (pollTimerRef.current !== null) {
        window.clearTimeout(pollTimerRef.current);
        pollTimerRef.current = null;
      }
      startImportPolling(active.gen, active.notifyOnDone);
    }
  }, [startImportPolling, windowVisible]);

  useEffect(() => {
    mountedRef.current = true;
    const recoveryGen = pollGenRef.current;
    void getDatabaseImportStatus()
      .then((status) => {
        if (!mountedRef.current || pollGenRef.current !== recoveryGen) {
          return;
        }
        if (status.running) {
          setImportStatus(status);
          startImportPolling(recoveryGen, true);
        }
      })
      .catch(() => {
        // Ignore recovery errors when Wails binding is unavailable.
      });
    return () => {
      mountedRef.current = false;
      stopImportPolling();
    };
  }, [startImportPolling, stopImportPolling]);

  useEffect(() => {
    if (!droppedSQLPath) {
      return;
    }
    setPendingSQLPath(droppedSQLPath);
    onConsumeSQLDrop();
    onNotify("ok", "File .sql / .sql.gz diterima. Pilih database target lalu klik Run Import.");
  }, [droppedSQLPath, onConsumeSQLDrop, onNotify]);

  const toggleMySQL = async () => {
    if (!info) return;
    setBusyKey("mysql-toggle");
    try {
      if (info.mysql.running) {
        await havenampApi.StopService("mysql");
        onNotify("ok", "MySQL dihentikan dengan aman.");
      } else {
        await havenampApi.StartService("mysql");
        onNotify("ok", `MySQL berjalan di port ${info.port}.`);
      }
      await loadData();
      await onRefreshDashboard();
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleOpenAdminer = async () => {
    setBusyKey("adminer");
    try {
      const res = await havenampApi.OpenAdminer();
      if (res.warnings && res.warnings.length > 0) {
        onNotify("warn", `${res.message} (${res.warnings.join(" | ")})`);
      } else {
        onNotify("ok", res.message);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleCreateDB = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = newDBName.trim();
    if (!cleaned) {
      return;
    }
    setBusyKey("create-db");
    try {
      await havenampApi.CreateDatabase(cleaned);
      setNewDBName("");
      await loadData();
      setImportTargetDB(cleaned);
      onNotify("ok", `Database ${cleaned} berhasil dibuat.`);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleDropDB = async (dbName: string) => {
    if (confirmDropDB !== dbName) {
      setConfirmDropDB(dbName);
      return;
    }
    setBusyKey(`drop-${dbName}`);
    try {
      await havenampApi.DropDatabase(dbName);
      setConfirmDropDB(null);
      await loadData();
      onNotify("ok", `Database ${dbName} telah dihapus.`);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const runImport = useCallback(
    async (dbName: string, filePath: string, fromPicker = false) => {
      if ((!fromPicker && importInFlightRef.current) || busyKey !== null || importStatus?.running) {
        if (fromPicker) {
          importInFlightRef.current = false;
        }
        return;
      }
      importInFlightRef.current = true;
      stopImportPolling();
      const activeGen = pollGenRef.current;
      setBusyKey(`import-${dbName}`);
      setCancelPending(false);
      setImportStatus({
        running: true,
        database: dbName,
        fileName: extractWindowsFileName(filePath),
        filePath,
        isGzip: filePath.toLowerCase().endsWith(".sql.gz"),
        bytesRead: 0,
        totalBytes: 0,
      });
      startImportPolling(activeGen, false);

      try {
        const res = await importDatabaseSQL(dbName, filePath);
        stopImportPolling();
        const finalStatus = await getDatabaseImportStatus().catch(() => null);
        if (!mountedRef.current) {
          return;
        }
        setImportStatus(finalStatus?.running ? finalStatus : null);
        setPendingSQLPath((curr) => (curr === filePath ? null : curr));
        await loadData();
        if (!mountedRef.current) {
          return;
        }
        if (finalStatus?.cancelled) {
          onNotify("warn", res.message || "Impor SQL dibatalkan.");
        } else if (res.success) {
          onNotify("ok", res.message || `Impor SQL ke database ${dbName} berhasil.`);
        } else {
          onNotify("err", res.message || "Impor SQL gagal.");
        }
      } catch (err) {
        stopImportPolling();
        if (mountedRef.current) {
          setImportStatus(null);
          onNotify("err", formatError(err));
        }
      } finally {
        importInFlightRef.current = false;
        if (mountedRef.current) {
          setBusyKey(null);
          setCancelPending(false);
        }
      }
    },
    [busyKey, importStatus?.running, loadData, onNotify, startImportPolling, stopImportPolling]
  );

  const handlePickAndImport = async (dbName: string) => {
    if (importInFlightRef.current || busyKey !== null || importStatus?.running) {
      return;
    }
    importInFlightRef.current = true;
    try {
      const picked = await pickSQLDumpFile();
      if (!picked.success && !picked.message) {
        importInFlightRef.current = false;
        return;
      }
      if (!picked.success) {
        importInFlightRef.current = false;
        onNotify("err", picked.message);
        return;
      }
      if (!picked.data) {
        importInFlightRef.current = false;
        return;
      }
      await runImport(dbName, picked.data, true);
    } catch (err) {
      importInFlightRef.current = false;
      onNotify("err", formatError(err));
    }
  };

  const handleCancelImport = async () => {
    if (cancelPending || !importStatus?.running) {
      return;
    }
    setCancelPending(true);
    try {
      const res = await cancelDatabaseImport();
      if (!res.success && res.message) {
        setCancelPending(false);
        onNotify("warn", res.message);
      }
    } catch (err) {
      setCancelPending(false);
      onNotify("err", formatError(err));
    }
  };

  const handleExportForDB = async (dbName: string) => {
    setBusyKey(`export-${dbName}`);
    try {
      const outPath = await havenampApi.SaveSQLFileDialog(`${dbName}.sql`);
      if (!outPath) {
        return;
      }
      await havenampApi.ExportDatabaseSQL(dbName, outPath);
      onNotify("ok", `Database ${dbName} berhasil diekspor ke ${outPath}.`);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const existingDbNames = databases.map((d) => d.name);
  const cloneValidationError = cloneSourceDB
    ? validateCloneTargetName(cloneTargetName, cloneSourceDB, existingDbNames)
    : null;

  const openCloneRow = (sourceName: string) => {
    if (busyKey !== null) {
      return;
    }
    setConfirmDropDB(null);
    setCloneSourceDB(sourceName);
    setCloneTargetName(suggestCloneDatabaseName(sourceName));
  };

  const cancelCloneRow = () => {
    if (busyKey !== null) {
      return;
    }
    setCloneSourceDB(null);
    setCloneTargetName("");
  };

  const handleCloneDB = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!cloneSourceDB || cloneValidationError !== null || busyKey !== null) {
      return;
    }
    const source = cloneSourceDB;
    const target = cloneTargetName.trim();
    setBusyKey(`clone-${source}`);
    try {
      const res = await duplicateDatabase(source, target);
      if (res.success) {
        setCloneSourceDB(null);
        setCloneTargetName("");
        await loadData();
        onNotify("ok", res.message);
      } else {
        onNotify("err", res.message);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const mysqlRunning = info?.mysql.running ?? false;
  const importing = Boolean(importStatus?.running) || Boolean(busyKey?.startsWith("import-"));
  const interactionLocked = busyKey !== null || importing;
  const importBytesRead = importStatus?.bytesRead ?? 0;
  const importTotalBytes = importStatus?.totalBytes ?? 0;
  const hasImportTotal = importTotalBytes > 0;
  const importPercent = hasImportTotal
    ? calculateProgressPercent(importBytesRead, importTotalBytes)
    : 0;
  const importDisplayFile =
    importStatus?.fileName || extractWindowsFileName(importStatus?.filePath ?? "") || "dump.sql";

  return (
    <div className="page">
      <div className="page-header">
        <div>
          <h2 className="page-title">Database</h2>
          <p className="page-desc">
            Manage local MySQL, open Adminer at <span className="mono">db.test</span>, and
            import or export <span className="mono">.sql / .sql.gz</span> dumps.
          </p>
        </div>

        <div className="btn-row">
          <button
            type="button"
            className="btn btn-primary"
            disabled={interactionLocked || !info?.adminerAvailable}
            onClick={handleOpenAdminer}
          >
            {busyKey === "adminer" ? "Opening..." : "Open db.test"}
          </button>
          <button
            type="button"
            className={`btn ${mysqlRunning ? "btn-danger-ghost" : "btn-success"}`}
            disabled={interactionLocked || !info?.mysql.installed}
            onClick={toggleMySQL}
          >
            {mysqlRunning ? "Stop MySQL" : "Start MySQL"}
          </button>
        </div>
      </div>

      <div className="panel">
        <div className="split-2" style={{ gap: 1, background: "var(--border)" }}>
          <div className="panel-body" style={{ background: "var(--surface)" }}>
            <div
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "space-between",
                gap: 10,
                marginBottom: 12,
              }}
            >
              <h3 className="panel-title">MySQL Server</h3>
              {mysqlRunning ? (
                <span className="pill pill-ok">Running</span>
              ) : info?.mysql.installed ? (
                <span className="pill pill-muted">Stopped</span>
              ) : (
                <span className="pill pill-warn">Not installed</span>
              )}
            </div>
            <div className="kv-list">
              <div className="kv-row">
                <span className="kv-key">Host</span>
                <span className="kv-val mono">{info?.host ?? "127.0.0.1"}</span>
              </div>
              <div className="kv-row">
                <span className="kv-key">Port</span>
                <span className="kv-val mono">{info?.port ?? 3306}</span>
              </div>
              <div className="kv-row">
                <span className="kv-key">User</span>
                <span className="kv-val">{`${info?.defaultUser ?? "root"} (no password)`}</span>
              </div>
              <div className="kv-row">
                <span className="kv-key">Data dir</span>
                <span className="kv-val mono truncate" title={info?.dataDir ?? undefined}>
                  {info?.dataDir ?? "-"}
                </span>
              </div>
            </div>
          </div>

          <div className="panel-body" style={{ background: "var(--surface)" }}>
            <div
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "space-between",
                gap: 10,
                marginBottom: 12,
              }}
            >
              <h3 className="panel-title">Adminer Web Client</h3>
              {info?.adminerAvailable ? (
                <span className="pill pill-ok">Ready (db.test)</span>
              ) : (
                <span className="pill pill-warn">Missing</span>
              )}
            </div>
            <div className="kv-list">
              <div className="kv-row">
                <span className="kv-key">URL</span>
                <span className="kv-val mono">{info?.adminerUrl ?? "http://db.test"}</span>
              </div>
              <div className="kv-row">
                <span className="kv-key">Auth</span>
                <span className="kv-val">local root (127.0.0.1)</span>
              </div>
              <div className="kv-row">
                <span className="kv-key">Binary</span>
                <span className="kv-val mono truncate" title={info?.adminerPath ?? undefined}>
                  {info?.adminerPath ?? "-"}
                </span>
              </div>
            </div>
          </div>
        </div>
      </div>

      {importStatus?.running && (
        <section
          className="db-import-progress"
          role="status"
          aria-live="polite"
          aria-label="Streaming SQL import progress"
        >
          <div className="db-import-progress-head">
            <div className="db-import-progress-meta">
              <strong className="db-import-progress-title">
                Importing into <span className="mono">{importStatus.database || "database"}</span>
              </strong>
              <span className="db-import-progress-file mono truncate" title={importDisplayFile}>
                {importDisplayFile}
              </span>
            </div>
            <div className="db-import-progress-actions">
              <span className="db-import-progress-bytes mono">
                {hasImportTotal
                  ? `${formatByteSize(importBytesRead)} / ${formatByteSize(importTotalBytes)}`
                  : formatByteSize(importBytesRead)}
              </span>
              <span className="db-import-progress-pct mono">
                {hasImportTotal ? `${importPercent}%` : "…"}
              </span>
              <button
                type="button"
                className="btn btn-xs btn-danger-ghost"
                disabled={cancelPending}
                onClick={() => void handleCancelImport()}
              >
                {cancelPending ? "Cancelling..." : "Cancel"}
              </button>
            </div>
          </div>
          <div
            className="db-import-progress-track"
            role="progressbar"
            aria-label={`Import progress for ${importStatus.database ?? "database"}`}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={hasImportTotal ? importPercent : undefined}
          >
            <div
              className={`db-import-progress-fill${hasImportTotal ? "" : " is-indeterminate"}`}
              style={hasImportTotal ? { transform: `scaleX(${importPercent / 100})` } : undefined}
            />
          </div>
        </section>
      )}

      {pendingSQLPath && (
        <div className="notice notice-info" style={{ flexWrap: "wrap", alignItems: "center" }}>
          <div style={{ minWidth: 0, flex: "1 1 260px" }}>
            <strong>SQL ready:</strong> <span className="mono">{pendingSQLPath}</span>
          </div>
          <div className="btn-row">
            <select
              className="select-input"
              aria-label="Target database for SQL import"
              value={importTargetDB}
              onChange={(e) => setImportTargetDB(e.target.value)}
              disabled={interactionLocked || !mysqlRunning || databases.length === 0}
            >
              {databases.length === 0 ? (
                <option value="">Create a database first</option>
              ) : (
                databases.map((d) => (
                  <option key={d.name} value={d.name}>
                    {d.name}
                  </option>
                ))
              )}
            </select>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={interactionLocked || !mysqlRunning || !importTargetDB}
              onClick={() => void runImport(importTargetDB, pendingSQLPath)}
            >
              {importing ? "Importing..." : "Run Import"}
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={interactionLocked}
              onClick={() => setPendingSQLPath(null)}
            >
              Cancel
            </button>
          </div>
        </div>
      )}

      <div className="panel">
        <div className="panel-header">
          <div>
            <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
              <h3 id="db-table-title" className="panel-title">
                Local Databases
              </h3>
              <span className="pill pill-muted mono">{databases.length}</span>
            </div>
            <div className="panel-subtitle">
              <span className="mono">utf8mb4_unicode_ci</span> · drop{" "}
              <span className="mono">.sql / .sql.gz</span> to import
            </div>
          </div>

          <form onSubmit={handleCreateDB} className="btn-row" style={{ alignItems: "center" }}>
            <input
              type="text"
              className="input-text mono"
              aria-label="New database name"
              placeholder="new_database_name"
              value={newDBName}
              disabled={!mysqlRunning || interactionLocked}
              onChange={(e) => setNewDBName(e.target.value)}
            />
            <button
              type="submit"
              className="btn btn-sm btn-primary"
              disabled={!mysqlRunning || interactionLocked || !newDBName.trim()}
            >
              {busyKey === "create-db" ? "Creating..." : "Create"}
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={!mysqlRunning || interactionLocked}
              onClick={() => void loadData()}
            >
              Refresh
            </button>
          </form>
        </div>

        {!mysqlRunning ? (
          <div className="empty-state">
            Start MySQL to inspect local databases and import or export{" "}
            <span className="mono">.sql / .sql.gz</span> files.
          </div>
        ) : databases.length === 0 ? (
          <div className="empty-state">
            No user databases yet. Create a database above or drop a{" "}
            <span className="mono">.sql / .sql.gz</span> file to import.
          </div>
        ) : (
          <div
            className="table-wrapper"
            tabIndex={0}
            role="region"
            aria-labelledby="db-table-title"
          >
            <table className="data-table">
              <thead>
                <tr>
                  <th>Database</th>
                  <th className="col-num">Tables</th>
                  <th className="col-num">Size</th>
                  <th className="col-actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                {databases.map((dbItem) => {
                  const isCloningThis = busyKey === `clone-${dbItem.name}`;
                  const isImportingThis =
                    busyKey === `import-${dbItem.name}` ||
                    (Boolean(importStatus?.running) && importStatus?.database === dbItem.name);
                  const isSystemDB = isSystemDatabase(dbItem.name);
                  const showCloneRow = cloneSourceDB === dbItem.name;
                  return (
                    <Fragment key={dbItem.name}>
                      <tr>
                        <td className="mono">{dbItem.name}</td>
                        <td className="col-num mono">{dbItem.tables}</td>
                        <td className="col-num mono">{dbItem.sizeMb.toFixed(2)} MB</td>
                        <td className="col-actions">
                          <div className="btn-row">
                            {!isSystemDB && (
                              <button
                                type="button"
                                className="btn btn-xs btn-ghost"
                                disabled={interactionLocked}
                                onClick={() => void handlePickAndImport(dbItem.name)}
                              >
                                {isImportingThis ? "Importing..." : "Import"}
                              </button>
                            )}
                            <button
                              type="button"
                              className="btn btn-xs btn-ghost"
                              disabled={interactionLocked}
                              onClick={() => handleExportForDB(dbItem.name)}
                            >
                              {busyKey === `export-${dbItem.name}` ? "Exporting..." : "Export .sql"}
                            </button>
                            {!isSystemDB && (
                              <button
                                type="button"
                                className="btn btn-xs btn-ghost"
                                disabled={interactionLocked}
                                onClick={() => openCloneRow(dbItem.name)}
                              >
                                {isCloningThis ? "Cloning..." : "Duplicate"}
                              </button>
                            )}
                            <button
                              type="button"
                              className="btn btn-xs btn-danger-ghost"
                              disabled={interactionLocked}
                              onClick={() => handleDropDB(dbItem.name)}
                            >
                              {confirmDropDB === dbItem.name ? "Confirm Drop" : "Drop"}
                            </button>
                          </div>
                        </td>
                      </tr>
                      {showCloneRow && (
                        <tr className="db-clone-row">
                          <td colSpan={4}>
                            <form className="db-clone-form" onSubmit={handleCloneDB}>
                              <div className="db-clone-controls">
                                <label
                                  className="db-clone-label"
                                  htmlFor={`clone-target-${dbItem.name}`}
                                >
                                  Clone <span className="mono">{dbItem.name}</span> to
                                </label>
                                <input
                                  id={`clone-target-${dbItem.name}`}
                                  type="text"
                                  className="input-text mono db-clone-input"
                                  maxLength={64}
                                  value={cloneTargetName}
                                  disabled={busyKey !== null}
                                  autoFocus
                                  onChange={(e) => setCloneTargetName(e.target.value)}
                                />
                                <div className="btn-row">
                                  <button
                                    type="submit"
                                    className="btn btn-xs btn-primary db-clone-submit"
                                    disabled={busyKey !== null || cloneValidationError !== null}
                                  >
                                    {isCloningThis ? (
                                      <>
                                        <span className="diag-spinner" aria-hidden="true" />
                                        <span>Cloning...</span>
                                      </>
                                    ) : (
                                      "Clone Now"
                                    )}
                                  </button>
                                  <button
                                    type="button"
                                    className="btn btn-xs btn-ghost"
                                    disabled={busyKey !== null}
                                    onClick={cancelCloneRow}
                                  >
                                    Cancel
                                  </button>
                                </div>
                              </div>
                              <div
                                className={`db-clone-feedback${cloneValidationError ? " is-error" : " muted"}`}
                                role="status"
                              >
                                {cloneValidationError ??
                                  "Streaming pipe in-memory (tanpa file .sql sementara)."}
                              </div>
                            </form>
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <DatabaseSnapshotCard
        mysqlRunning={mysqlRunning}
        refreshToken={snapshotRefreshToken}
        onDatabaseMutated={loadData}
        onNotify={onNotify}
      />
    </div>
  );
});