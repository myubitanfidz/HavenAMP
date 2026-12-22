import { useCallback, useEffect, useRef, useState, type MutableRefObject } from "react";
import type { AppLogcatTarget } from "../components/AppLogcatModal";
import type { ApkModalState } from "../components/MobileApkModal";
import type {
  MobileDevicesState,
  Project,
  ProjectMobileInfo,
} from "../types/havenamp";
import {
  formatRunOnDeviceLabel,
  resolveActiveOnlineTarget,
  resolveActiveTargetSerial,
} from "./deviceHelpers";
import {
  cancelProjectMobileBuild,
  formatError,
  getMobileDevicesState,
  getProjectMobileInfos,
  runProjectOnDevice,
} from "./wailsBridge";

interface UseProjectMobileActionsOptions {
  projectsMobileKey: string;
  isBusyRef: MutableRefObject<boolean>;
  mountedRef: MutableRefObject<boolean>;
  setBusyKey: (key: string | null) => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export function useProjectMobileActions({
  projectsMobileKey,
  isBusyRef,
  mountedRef,
  setBusyKey,
  onNotify,
}: UseProjectMobileActionsOptions) {
  const [mobileInfos, setMobileInfos] = useState<Record<string, ProjectMobileInfo>>({});
  const [mobileDevicesState, setMobileDevicesState] = useState<MobileDevicesState | null>(null);
  const [apkModal, setApkModal] = useState<ApkModalState | null>(null);
  const [logcatTarget, setLogcatTarget] = useState<AppLogcatTarget | null>(null);
  const mobileLoadSeqRef = useRef(0);

  const loadMobileInfos = useCallback(async () => {
    const seq = ++mobileLoadSeqRef.current;
    try {
      const infos = await getProjectMobileInfos();
      if (!mountedRef.current || seq !== mobileLoadSeqRef.current) {
        return;
      }
      setMobileInfos(infos);
      const hasMobile = Object.values(infos).some((info) => info?.isMobile);
      if (!hasMobile) {
        setMobileDevicesState(null);
        return;
      }
      try {
        const devicesState = await getMobileDevicesState();
        if (mountedRef.current && seq === mobileLoadSeqRef.current) {
          setMobileDevicesState(devicesState);
        }
      } catch {
        // Non-fatal when ADB or device scan is unavailable.
      }
    } catch {
      // Non-fatal when mobile info bridge is unavailable.
    }
  }, [mountedRef]);

  useEffect(() => {
    void loadMobileInfos();
  }, [loadMobileInfos, projectsMobileKey]);

  const handleRunOnDevice = useCallback(
    async (project: Project, mobileInfo: ProjectMobileInfo) => {
      if (isBusyRef.current || !mobileInfo.applicationId || mobileInfo.buildStatus?.running) {
        return;
      }
      const target = resolveActiveOnlineTarget(mobileDevicesState);
      const serial = target?.serial ?? "";
      const activeTargetName = target?.name ?? "";

      setBusyKey(`run-mobile-${project.id}`);
      try {
        const res = await runProjectOnDevice(project.id, serial);
        if (!mountedRef.current) {
          return;
        }
        if (res.status === "launched") {
          onNotify("ok", res.message || `Launched ${mobileInfo.applicationId}.`);
        } else if (res.status === "apk_missing") {
          setApkModal({
            projectId: project.id,
            serial: res.serial || serial,
            deviceName:
              res.deviceName || activeTargetName || res.serial || serial || "Target Device",
            applicationId: res.applicationId || mobileInfo.applicationId,
            projectType: res.projectType || mobileInfo.projectType,
            detectedApkPath: res.detectedApkPath || mobileInfo.detectedApkPath,
            busyAction: null,
            canceling: false,
            error: "",
            hint: "",
          });
        } else if (res.status === "device_offline") {
          onNotify("warn", res.message || "Target Android device is offline.");
        } else {
          onNotify("err", res.message || "Failed to launch project on device.");
        }
      } catch (err) {
        if (!mountedRef.current) {
          return;
        }
        onNotify("err", formatError(err));
      } finally {
        if (mountedRef.current) {
          setBusyKey(null);
        }
      }
    },
    [isBusyRef, mobileDevicesState, mountedRef, onNotify, setBusyKey]
  );

  const handleOpenLogcat = useCallback(
    (mobileInfo: ProjectMobileInfo) => {
      if (!mobileInfo.applicationId) {
        return;
      }
      const target = resolveActiveOnlineTarget(mobileDevicesState);
      if (!target) {
        onNotify(
          "warn",
          "Tidak ada perangkat Android online. Hubungkan perangkat di menu Devices terlebih dahulu."
        );
        return;
      }
      setLogcatTarget({
        serial: target.serial,
        deviceName: target.name || target.serial,
        initialAppId: mobileInfo.applicationId,
        autoStart: true,
      });
    },
    [mobileDevicesState, onNotify]
  );

  const handleCancelMobileBuild = useCallback(
    async (project: Project) => {
      if (isBusyRef.current) {
        return;
      }
      setBusyKey(`cancel-mobile-${project.id}`);
      try {
        const res = await cancelProjectMobileBuild(project.id);
        if (!mountedRef.current) {
          return;
        }
        onNotify(
          res.success ? (res.warnings?.length ? "warn" : "ok") : "err",
          res.message ||
            (res.success ? "Build cancellation requested." : "Failed to cancel build.")
        );
        await loadMobileInfos();
      } catch (err) {
        if (!mountedRef.current) {
          return;
        }
        onNotify("err", formatError(err));
      } finally {
        if (mountedRef.current) {
          setBusyKey(null);
        }
      }
    },
    [isBusyRef, loadMobileInfos, mountedRef, onNotify, setBusyKey]
  );

  const activeTargetSerial = resolveActiveTargetSerial(mobileDevicesState);
  const defaultRunOnDeviceLabel = formatRunOnDeviceLabel(mobileDevicesState, false);

  return {
    mobileInfos,
    apkModal,
    setApkModal,
    logcatTarget,
    setLogcatTarget,
    loadMobileInfos,
    handleRunOnDevice,
    handleOpenLogcat,
    handleCancelMobileBuild,
    activeTargetSerial,
    defaultRunOnDeviceLabel,
  };
}
