import { Fragment, memo, useCallback, useEffect, useState } from "react";
import { DatabaseSnapshotCard } from "../components/DatabaseSnapshotCard";
import {
  isSystemDatabase,
  suggestCloneDatabaseName,
  validateCloneTargetName,
} from "../lib/dbBackupHelpers";
import { duplicateDatabase, formatError, havenampApi } from "../lib/wailsBridge";
import type { DatabaseInfo, DatabaseOverview } from "../types/havenamp";

interface DatabaseViewProps {
  droppedSQLPath: string | null;
  onConsumeSQLDrop: () => void;
  onRefreshDashboard: () => Promise<void>;
  onAdminerStatusChange?: (available: boolean) => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const DatabaseView = memo(function DatabaseView({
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

  useEffect(() => {
    if (!droppedSQLPath) {
      return;
    }
    setPendingSQLPath(droppedSQLPath);
    onConsumeSQLDrop();
    onNotify("ok", "File .sql diterima. Pilih database target lalu klik Jalankan Impor.");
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

  const handleImportForDB = async (dbName: string, presetFile?: string) => {
    setBusyKey(`import-${dbName}`);
    try {
      const sqlFile =
        presetFile || (await havenampApi.PickSQLFileDialog(`Pilih File .sql untuk ${dbName}`));
      if (!sqlFile) {
        return;
      }
      await havenampApi.ImportDatabaseSQL(dbName, sqlFile);
      if (presetFile) {
        setPendingSQLPath(null);
      }
      await loadData();
      onNotify("ok", `Impor SQL ke database ${dbName} berhasil.`);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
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

  return (
    <div className="page">
      <div className="page-header">
        <div>
          <h2 className="page-title">Database</h2>
          <p className="page-desc">
            Manage local MySQL, open Adminer at <span className="mono">db.test</span>, and
            import or export <span className="mono">.sql</span> dumps.
          </p>
        </div>

        <div className="btn-row">
          <button
            type="button"
            className="btn btn-primary"
            disabled={busyKey !== null || !info?.adminerAvailable}
            onClick={handleOpenAdminer}
          >
            {busyKey === "adminer" ? "Opening..." : "Open db.test"}
          </button>
          <button
            type="button"
            className={`btn ${mysqlRunning ? "btn-danger-ghost" : "btn-success"}`}
            disabled={busyKey !== null || !info?.mysql.installed}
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
              disabled={!mysqlRunning || databases.length === 0}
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
              disabled={busyKey !== null || !mysqlRunning || !importTargetDB}
              onClick={() => handleImportForDB(importTargetDB, pendingSQLPath)}
            >
              {busyKey?.startsWith("import-") ? "Importing..." : "Run Import"}
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={busyKey !== null}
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
              <span className="mono">.sql</span> to import
            </div>
          </div>

          <form onSubmit={handleCreateDB} className="btn-row" style={{ alignItems: "center" }}>
            <input
              type="text"
              className="input-text mono"
              aria-label="New database name"
              placeholder="new_database_name"
              value={newDBName}
              disabled={!mysqlRunning || busyKey !== null}
              onChange={(e) => setNewDBName(e.target.value)}
            />
            <button
              type="submit"
              className="btn btn-sm btn-primary"
              disabled={!mysqlRunning || busyKey !== null || !newDBName.trim()}
            >
              {busyKey === "create-db" ? "Creating..." : "Create"}
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={!mysqlRunning || busyKey !== null}
              onClick={() => void loadData()}
            >
              Refresh
            </button>
          </form>
        </div>

        {!mysqlRunning ? (
          <div className="empty-state">
            Start MySQL to inspect local databases and import or export{" "}
            <span className="mono">.sql</span> files.
          </div>
        ) : databases.length === 0 ? (
          <div className="empty-state">
            No user databases yet. Create a database above or drop a{" "}
            <span className="mono">.sql</span> file to import.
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
                  const showCloneRow = cloneSourceDB === dbItem.name;
                  return (
                    <Fragment key={dbItem.name}>
                      <tr>
                        <td className="mono">{dbItem.name}</td>
                        <td className="col-num mono">{dbItem.tables}</td>
                        <td className="col-num mono">{dbItem.sizeMb.toFixed(2)} MB</td>
                        <td className="col-actions">
                          <div className="btn-row">
                            <button
                              type="button"
                              className="btn btn-xs btn-ghost"
                              disabled={busyKey !== null}
                              onClick={() => handleImportForDB(dbItem.name)}
                            >
                              {busyKey === `import-${dbItem.name}` ? "Importing..." : "Import .sql"}
                            </button>
                            <button
                              type="button"
                              className="btn btn-xs btn-ghost"
                              disabled={busyKey !== null}
                              onClick={() => handleExportForDB(dbItem.name)}
                            >
                              {busyKey === `export-${dbItem.name}` ? "Exporting..." : "Export .sql"}
                            </button>
                            {!isSystemDatabase(dbItem.name) && (
                              <button
                                type="button"
                                className="btn btn-xs btn-ghost"
                                disabled={busyKey !== null}
                                onClick={() => openCloneRow(dbItem.name)}
                              >
                                {isCloningThis ? "Cloning..." : "Duplicate"}
                              </button>
                            )}
                            <button
                              type="button"
                              className="btn btn-xs btn-danger-ghost"
                              disabled={busyKey !== null}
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