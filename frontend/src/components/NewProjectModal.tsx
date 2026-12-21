import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import {
  PROJECT_TYPE_PHP,
  PROJECT_TYPE_PROXY,
  slugifyFolderName,
  validateProxyPort,
} from "../lib/projectProxyHelpers";
import { addProxyProject, formatError, havenampApi, subscribeWailsEvent } from "../lib/wailsBridge";
import type {
  CreateProjectProgress,
  CreateProjectResult,
  ProjectSyncResult,
  ProjectTemplate,
  ProjectType,
} from "../types/havenamp";

interface NewProjectModalProps {
  open: boolean;
  onClose: () => void;
  onCreatingChange?: (creating: boolean) => void;
  onCreated: (result: CreateProjectResult) => Promise<void> | void;
  onProxyAdded?: (result: ProjectSyncResult) => Promise<void> | void;
  nginxHttpPort?: number;
  nginxHttpsPort?: number;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

const PROJECT_NAME_RE = /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/;
const DB_NAME_RE = /^[a-z0-9_]{1,64}$/;

const TEMPLATE_OPTIONS: Array<{
  value: ProjectTemplate;
  label: string;
  hint: string;
}> = [
  {
    value: "starter",
    label: "index.php tes cepat",
    hint: "Membuat folder proyek dengan file index.php siap uji.",
  },
  {
    value: "empty",
    label: "Folder kosong",
    hint: "Membuat folder kosong + virtual host .test langsung aktif.",
  },
  {
    value: "laravel",
    label: "Laravel 1 Klik",
    hint: "Membuat proyek Laravel baru lengkap dengan .env & public root.",
  },
];

function validateProjectName(raw: string): string | null {
  const value = raw.trim();
  if (!value) {
    return "Nama proyek wajib diisi.";
  }
  if (value.length > 63) {
    return "Nama proyek maksimal 63 karakter.";
  }
  if (!PROJECT_NAME_RE.test(value)) {
    return "Gunakan huruf kecil, angka, dan tanda hubung (-), tanpa diawali/diakhiri (-).";
  }
  return null;
}

function validateDatabaseName(raw: string): string | null {
  const value = raw.trim();
  if (!value) {
    return "Nama database wajib diisi.";
  }
  if (value.length > 64) {
    return "Nama database maksimal 64 karakter.";
  }
  if (!DB_NAME_RE.test(value)) {
    return "Gunakan huruf kecil, angka, dan garis bawah (_) maksimal 64 karakter.";
  }
  return null;
}

function joinWinPath(dir: string, leaf: string): string {
  const cleanDir = dir.trim().replace(/[\\/]+$/, "");
  if (!cleanDir) {
    return leaf;
  }
  return `${cleanDir}\\${leaf}`;
}

function isOutsideDialog(
  e: React.PointerEvent<HTMLDialogElement>,
  dialog: HTMLDialogElement
): boolean {
  const rect = dialog.getBoundingClientRect();
  return (
    e.clientX < rect.left ||
    e.clientX > rect.right ||
    e.clientY < rect.top ||
    e.clientY > rect.bottom
  );
}

/** Native <dialog> modal for creating a PHP project or registering a local reverse-proxy vhost. */
export function NewProjectModal({
  open,
  onClose,
  onCreatingChange,
  onCreated,
  onProxyAdded,
  nginxHttpPort,
  nginxHttpsPort,
  onNotify,
}: NewProjectModalProps) {
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const prevOpenRef = useRef(false);
  const pressedOutsideRef = useRef(false);
  const ignoreCloseRef = useRef(false);
  const mountedRef = useRef(true);
  const creatingRef = useRef(false);
  const logBoxRef = useRef<HTMLDivElement | null>(null);
  const nameInputRef = useRef<HTMLInputElement | null>(null);
  const dbInputRef = useRef<HTMLInputElement | null>(null);
  const proxyFolderBtnRef = useRef<HTMLButtonElement | null>(null);
  const proxyPortInputRef = useRef<HTMLInputElement | null>(null);

  const titleId = useId();
  const nameInputId = useId();
  const nameErrorId = useId();
  const dbInputId = useId();
  const dbErrorId = useId();
  const proxyFolderLabelId = useId();
  const proxyFolderErrorId = useId();
  const proxyPortInputId = useId();
  const proxyPortHintId = useId();
  const proxyPortErrorId = useId();

  const [projectType, setProjectType] = useState<ProjectType>(PROJECT_TYPE_PHP);
  const [name, setName] = useState("");
  const [nameError, setNameError] = useState<string | null>(null);
  const [parentDir, setParentDir] = useState("");
  const [template, setTemplate] = useState<ProjectTemplate>("starter");
  const [createDb, setCreateDb] = useState(false);
  const [dbName, setDbName] = useState("");
  const [dbNameEdited, setDbNameEdited] = useState(false);
  const [dbError, setDbError] = useState<string | null>(null);
  const [runMigrate, setRunMigrate] = useState(true);

  const [proxyFolder, setProxyFolder] = useState("");
  const [proxyFolderError, setProxyFolderError] = useState<string | null>(null);
  const [proxyPort, setProxyPort] = useState("");
  const [proxyPortError, setProxyPortError] = useState<string | null>(null);

  const [creating, setCreating] = useState(false);
  const [canceling, setCanceling] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [logs, setLogs] = useState<string[]>([]);
  const [progressMeta, setProgressMeta] = useState<{ stage: string; percent?: number } | null>(
    null
  );

  const isProxy = projectType === PROJECT_TYPE_PROXY;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      onCreatingChange?.(false);
    };
  }, [onCreatingChange]);

  useEffect(() => {
    creatingRef.current = creating;
    onCreatingChange?.(creating);
  }, [creating, onCreatingChange]);

  const requestCloseDialog = () => {
    if (creating) {
      return;
    }
    const dialog = dialogRef.current;
    if (dialog?.open) {
      dialog.close();
      return;
    }
    onClose();
  };

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }

    if (open) {
      if (!dialog.open) {
        dialog.showModal();
      }
      if (!prevOpenRef.current) {
        setProjectType(PROJECT_TYPE_PHP);
        setName("");
        setNameError(null);
        setTemplate("starter");
        setCreateDb(false);
        setDbName("");
        setDbNameEdited(false);
        setDbError(null);
        setRunMigrate(true);
        setProxyFolder("");
        setProxyFolderError(null);
        setProxyPort("");
        setProxyPortError(null);
        setSubmitError(null);
        setLogs([]);
        setProgressMeta(null);
        setCanceling(false);

        void havenampApi
          .GetDefaultProjectsDir()
          .then((dir) => {
            if (mountedRef.current && dir) {
              setParentDir(dir);
            }
          })
          .catch(() => {});
      }
    } else {
      if (dialog.open) {
        ignoreCloseRef.current = true;
        dialog.close();
      }
      if (!creating) {
        setLogs([]);
        setProgressMeta(null);
        setSubmitError(null);
      }
    }

    prevOpenRef.current = open;
  }, [creating, open]);

  useEffect(() => {
    const dialog = dialogRef.current;
    return () => {
      if (dialog?.open) {
        ignoreCloseRef.current = true;
        dialog.close();
      }
    };
  }, []);

  useEffect(() => {
    if ((!open && !creating) || isProxy) {
      return;
    }
    return subscribeWailsEvent<CreateProjectProgress>("project:create-progress", (payload) => {
      if (!payload) {
        return;
      }
      setProgressMeta({ stage: payload.stage, percent: payload.percent });
      if (payload.line) {
        setLogs((prev) => {
          const next = [...prev, payload.line];
          return next.length > 400 ? next.slice(next.length - 400) : next;
        });
      }
    });
  }, [open, creating, isProxy]);

  useEffect(() => {
    const id = window.requestAnimationFrame(() => {
      const el = logBoxRef.current;
      if (el) {
        el.scrollTop = el.scrollHeight;
      }
    });
    return () => window.cancelAnimationFrame(id);
  }, [logs]);

  const handleSwitchProjectType = (nextType: ProjectType) => {
    if (creating || nextType === projectType) {
      return;
    }
    setProjectType(nextType);
    setSubmitError(null);
    setProxyFolderError(null);
    setProxyPortError(null);
    setDbError(null);
  };

  const handleNameChange = (nextValue: string) => {
    setName(nextValue);
    if (nameError) {
      setNameError(null);
    }
    if (!dbNameEdited) {
      setDbName(nextValue.trim().replace(/-/g, "_"));
      if (dbError) {
        setDbError(null);
      }
    }
  };

  const handleDbNameChange = (nextValue: string) => {
    setDbName(nextValue);
    setDbNameEdited(true);
    if (dbError) {
      setDbError(null);
    }
  };

  const handlePickParentDir = async () => {
    if (creating) {
      return;
    }
    try {
      const picked = await havenampApi.PickFolderDialog("Pilih Folder Induk Proyek");
      if (picked) {
        setParentDir(picked);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    }
  };

  const handlePickProxyFolder = async () => {
    if (creating) {
      return;
    }
    try {
      const picked = await havenampApi.PickFolderDialog("Pilih Folder Proyek Reverse Proxy");
      if (picked) {
        setProxyFolder(picked);
        setProxyFolderError(null);
        if (!name.trim()) {
          const slug = slugifyFolderName(picked);
          if (slug) {
            handleNameChange(slug);
          }
        }
      }
    } catch (err) {
      onNotify("err", formatError(err));
    }
  };

  const handleCancelClick = async () => {
    if (!creating) {
      requestCloseDialog();
      return;
    }
    if (isProxy || canceling) {
      return;
    }
    setCanceling(true);
    setLogs((prev) => [...prev, "Membatalkan pembuatan proyek..."]);
    try {
      await havenampApi.CancelProjectCreate();
    } catch (err) {
      onNotify("err", formatError(err));
      setCanceling(false);
    }
  };

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (creating) {
      return;
    }

    const trimmedName = name.trim();
    const nextNameErr = validateProjectName(trimmedName);

    if (isProxy) {
      const trimmedFolder = proxyFolder.trim();
      const nextFolderErr = trimmedFolder ? null : "Folder proyek wajib dipilih.";
      const portRes = validateProxyPort(proxyPort, nginxHttpPort, nginxHttpsPort);

      setProxyFolderError(nextFolderErr);
      setNameError(nextNameErr);
      setProxyPortError(portRes.error);

      if (nextFolderErr) {
        proxyFolderBtnRef.current?.focus();
        return;
      }
      if (nextNameErr) {
        nameInputRef.current?.focus();
        return;
      }
      if (portRes.port === null) {
        proxyPortInputRef.current?.focus();
        return;
      }

      creatingRef.current = true;
      setCreating(true);
      setCanceling(false);
      setSubmitError(null);

      try {
        const res = await addProxyProject(trimmedFolder, `${trimmedName}.test`, portRes.port);
        const domain = res.project?.domain ?? `${trimmedName}.test`;
        if (res.warning) {
          onNotify("warn", `Proyek ${domain} ditambahkan dengan catatan: ${res.warning}`);
        } else {
          onNotify("ok", `Proyek reverse proxy ${domain} siap diakses.`);
        }
        await onProxyAdded?.(res);
        creatingRef.current = false;
        setCreating(false);
        setCanceling(false);
        if (dialogRef.current?.open) {
          dialogRef.current.close();
        } else {
          onClose();
        }
      } catch (err) {
        const msg = formatError(err);
        setSubmitError(msg);
        onNotify("err", msg);
      } finally {
        creatingRef.current = false;
        setCreating(false);
        setCanceling(false);
      }
      return;
    }

    const trimmedDb = dbName.trim();
    const nextDbErr = createDb ? validateDatabaseName(trimmedDb) : null;

    setNameError(nextNameErr);
    setDbError(nextDbErr);

    if (nextNameErr) {
      nameInputRef.current?.focus();
      return;
    }
    if (nextDbErr) {
      dbInputRef.current?.focus();
      return;
    }

    creatingRef.current = true;
    setCreating(true);
    setCanceling(false);
    setSubmitError(null);
    setLogs([`Menyiapkan proyek ${trimmedName} (${template})...`]);
    setProgressMeta({ stage: "preparing", percent: 0 });

    try {
      const res = await havenampApi.CreateProject({
        name: trimmedName,
        template,
        parentDir: parentDir.trim() || undefined,
        createDb,
        dbName: createDb ? trimmedDb : undefined,
        runMigrate: template === "laravel" && createDb ? runMigrate : false,
      });

      if (res.warnings?.length) {
        onNotify(
          "warn",
          `Proyek ${res.project.domain} dibuat dengan catatan: ${res.warnings.join(" | ")}`
        );
      } else {
        onNotify("ok", `Proyek ${res.project.domain} berhasil dibuat.`);
      }

      await onCreated(res);
      creatingRef.current = false;
      setCreating(false);
      setCanceling(false);
      if (dialogRef.current?.open) {
        dialogRef.current.close();
      } else {
        onClose();
      }
    } catch (err) {
      const msg = formatError(err);
      setSubmitError(msg);
      setLogs((prev) => [...prev, `ERROR: ${msg}`]);
      onNotify("err", msg);
    } finally {
      creatingRef.current = false;
      setCreating(false);
      setCanceling(false);
    }
  };

  const slugPreview = name.trim() || "nama-proyek";
  const folderPreview = joinWinPath(parentDir || "<Folder Proyek Default>", slugPreview);
  const domainPreview = `http://${slugPreview}.test`;
  const pct =
    typeof progressMeta?.percent === "number"
      ? Math.max(0, Math.min(100, Math.round(progressMeta.percent)))
      : null;
  const proxyPortDescribedBy = proxyPortError
    ? `${proxyPortErrorId} ${proxyPortHintId}`
    : proxyPortHintId;

  return (
    <dialog
      ref={dialogRef}
      className="update-modal project-modal"
      aria-labelledby={titleId}
      {...({ closedby: creating ? "none" : "any" } as Record<string, string>)}
      onCancel={(e) => {
        if (creating) {
          e.preventDefault();
        }
      }}
      onClose={() => {
        if (dialogRef.current) {
          dialogRef.current.returnValue = "";
        }
        if (ignoreCloseRef.current) {
          ignoreCloseRef.current = false;
          return;
        }
        if (creatingRef.current) {
          dialogRef.current?.showModal();
          return;
        }
        setLogs([]);
        setProgressMeta(null);
        setSubmitError(null);
        onClose();
      }}
      onPointerDown={(e) => {
        if (creating || "closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        pressedOutsideRef.current = dialog ? isOutsideDialog(e, dialog) : false;
      }}
      onPointerUp={(e) => {
        if (creating || "closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        const wasOutside = pressedOutsideRef.current;
        pressedOutsideRef.current = false;
        if (wasOutside && dialog && isOutsideDialog(e, dialog)) {
          requestCloseDialog();
        }
      }}
    >
      <form className="update-modal-card" onSubmit={(e) => void handleSubmit(e)} noValidate>
        <header className="update-modal-head">
          <h1 id={titleId} className="update-modal-title">
            Proyek Baru
          </h1>
          <span className="pill pill-round pill-muted mono">{domainPreview}</span>
        </header>

        <div className="update-modal-body">
          <fieldset className="provider-switch project-type-switch" disabled={creating}>
            <legend className="sr-only">Jenis proyek</legend>
            <label className={`provider-option ${!isProxy ? "active" : ""}`}>
              <input
                type="radio"
                className="sr-only"
                name="project-type"
                value={PROJECT_TYPE_PHP}
                checked={!isProxy}
                onChange={() => handleSwitchProjectType(PROJECT_TYPE_PHP)}
              />
              <span>PHP</span>
            </label>
            <label className={`provider-option ${isProxy ? "active" : ""}`}>
              <input
                type="radio"
                className="sr-only"
                name="project-type"
                value={PROJECT_TYPE_PROXY}
                checked={isProxy}
                onChange={() => handleSwitchProjectType(PROJECT_TYPE_PROXY)}
              />
              <span>Reverse Proxy</span>
            </label>
          </fieldset>

          {submitError && (
            <div className="notice notice-err" role="alert">
              <span>{submitError}</span>
            </div>
          )}

          {isProxy && (
            <div className="form-field">
              <span id={proxyFolderLabelId} className="project-preview-label">
                Folder Proyek
              </span>
              <div className="project-preview-box">
                <div className="project-preview-row">
                  <div className="project-preview-meta">
                    <span
                      className={`mono project-preview-path${proxyFolder ? "" : " muted"}`}
                      title={proxyFolder || undefined}
                    >
                      {proxyFolder || "Belum ada folder dipilih"}
                    </span>
                  </div>
                  <button
                    ref={proxyFolderBtnRef}
                    type="button"
                    className="btn btn-xs btn-ghost"
                    disabled={creating}
                    aria-labelledby={proxyFolderLabelId}
                    aria-describedby={proxyFolderError ? proxyFolderErrorId : undefined}
                    onClick={() => void handlePickProxyFolder()}
                  >
                    Pilih Folder
                  </button>
                </div>
              </div>
              {proxyFolderError && (
                <span id={proxyFolderErrorId} className="field-error" role="alert">
                  {proxyFolderError}
                </span>
              )}
            </div>
          )}

          <div className="form-field">
            <label htmlFor={nameInputId}>Nama Proyek</label>
            <input
              ref={nameInputRef}
              id={nameInputId}
              type="text"
              className="input-text mono"
              placeholder="mis. toko-ku"
              value={name}
              disabled={creating}
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              aria-invalid={nameError ? "true" : undefined}
              aria-describedby={nameError ? nameErrorId : undefined}
              onChange={(e) => handleNameChange(e.target.value)}
              onBlur={() => setNameError(validateProjectName(name))}
            />
            {nameError && (
              <span id={nameErrorId} className="field-error" role="alert">
                {nameError}
              </span>
            )}
          </div>

          {isProxy ? (
            <div className="form-field">
              <label htmlFor={proxyPortInputId}>Target Port</label>
              <div className={`proxy-port-input-group${proxyPortError ? " is-invalid" : ""}`}>
                <span className="proxy-port-prefix mono" aria-hidden="true">
                  127.0.0.1:
                </span>
                <input
                  ref={proxyPortInputRef}
                  id={proxyPortInputId}
                  type="text"
                  inputMode="numeric"
                  className="proxy-port-input mono tabular"
                  placeholder="5173"
                  value={proxyPort}
                  disabled={creating}
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  aria-invalid={proxyPortError ? "true" : undefined}
                  aria-describedby={proxyPortDescribedBy}
                  onChange={(e) => {
                    setProxyPort(e.target.value);
                    if (proxyPortError) {
                      setProxyPortError(null);
                    }
                  }}
                  onBlur={() =>
                    setProxyPortError(
                      validateProxyPort(proxyPort, nginxHttpPort, nginxHttpsPort).error
                    )
                  }
                />
              </div>
              <span id={proxyPortHintId} className="proxy-port-hint">
                5173 (Vite) · 3000 (Next.js/Node) · 8080 (Go/Python)
              </span>
              {proxyPortError && (
                <span id={proxyPortErrorId} className="field-error" role="alert">
                  {proxyPortError}
                </span>
              )}
            </div>
          ) : (
            <>
              <div className="project-preview-box">
                <div className="project-preview-row">
                  <div className="project-preview-meta">
                    <span className="project-preview-label">Folder Target</span>
                    <span className="mono project-preview-path" title={folderPreview}>
                      {folderPreview}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="btn btn-xs btn-ghost"
                    disabled={creating}
                    onClick={() => void handlePickParentDir()}
                  >
                    Ubah Folder
                  </button>
                </div>
                <div className="project-preview-row">
                  <div className="project-preview-meta">
                    <span className="project-preview-label">Domain Lokal</span>
                    <span className="mono project-preview-domain">{domainPreview}</span>
                  </div>
                </div>
              </div>

              <fieldset className="template-fieldset" disabled={creating}>
                <legend>Template Proyek</legend>
                <div className="template-radio-grid">
                  {TEMPLATE_OPTIONS.map((opt) => {
                    const selected = template === opt.value;
                    return (
                      <label
                        key={opt.value}
                        className={`template-radio-card ${selected ? "selected" : ""}`}
                      >
                        <input
                          type="radio"
                          name="project-template"
                          value={opt.value}
                          checked={selected}
                          onChange={() => setTemplate(opt.value)}
                        />
                        <span className="template-radio-content">
                          <span className="template-radio-title">{opt.label}</span>
                          <span className="template-radio-hint">{opt.hint}</span>
                        </span>
                      </label>
                    );
                  })}
                </div>
              </fieldset>

              <div className="project-db-section">
                <label className="check-label">
                  <input
                    type="checkbox"
                    checked={createDb}
                    disabled={creating}
                    onChange={(e) => {
                      const checked = e.target.checked;
                      setCreateDb(checked);
                      if (!checked) {
                        setDbError(null);
                      } else if (!dbNameEdited) {
                        setDbName(name.trim().replace(/-/g, "_"));
                      }
                    }}
                  />
                  <span>Sekalian buat database MySQL</span>
                </label>

                {createDb && (
                  <div className="form-field">
                    <label htmlFor={dbInputId}>Nama Database</label>
                    <input
                      ref={dbInputRef}
                      id={dbInputId}
                      type="text"
                      className="input-text mono"
                      placeholder="mis. toko_ku"
                      value={dbName}
                      disabled={creating}
                      autoCorrect="off"
                      autoCapitalize="none"
                      spellCheck={false}
                      aria-invalid={dbError ? "true" : undefined}
                      aria-describedby={dbError ? dbErrorId : undefined}
                      onChange={(e) => handleDbNameChange(e.target.value)}
                      onBlur={() => setDbError(validateDatabaseName(dbName))}
                    />
                    {dbError && (
                      <span id={dbErrorId} className="field-error" role="alert">
                        {dbError}
                      </span>
                    )}
                  </div>
                )}

                {template === "laravel" && createDb && (
                  <label className="check-label">
                    <input
                      type="checkbox"
                      checked={runMigrate}
                      disabled={creating}
                      onChange={(e) => setRunMigrate(e.target.checked)}
                    />
                    <span>Jalankan migrasi awal (php artisan migrate)</span>
                  </label>
                )}
              </div>

              {(creating || logs.length > 0) && (
                <div className="create-log-wrap">
                  <div className="progress-meta">
                    <span>{progressMeta?.stage || "Log proses"}</span>
                    {pct !== null && <span>{pct}%</span>}
                  </div>
                  {pct !== null && <progress className="progress-bar" max={100} value={pct} />}
                  <div
                    ref={logBoxRef}
                    className="create-log-box"
                    role="log"
                    aria-live="polite"
                    aria-label="Log pembuatan proyek"
                  >
                    {logs.join("\n")}
                  </div>
                </div>
              )}
            </>
          )}
        </div>

        <footer className="update-modal-footer">
          <button
            type="button"
            className="btn btn-ghost"
            disabled={canceling || (isProxy && creating)}
            onClick={() => void handleCancelClick()}
          >
            {canceling ? "Membatalkan..." : "Batal"}
          </button>
          <button type="submit" className="btn btn-primary" disabled={creating}>
            {isProxy
              ? creating
                ? "Menambahkan Proxy..."
                : "Tambah Reverse Proxy"
              : creating
                ? "Membuat Proyek..."
                : "Buat Proyek"}
          </button>
        </footer>
      </form>
    </dialog>
  );
}
