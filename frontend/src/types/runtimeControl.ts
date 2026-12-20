import type { Project } from "./havenamp";

export interface NginxValidationResult {
  valid: boolean;
  output: string;
  errorFile?: string;
  errorLine?: number;
  errorMessage?: string;
}

export interface PHPExtensionInfo {
  name: string;
  dllName: string;
  enabled: boolean;
  loaded: boolean;
  recommended: boolean;
}

export interface PHPExtensionToggleResult {
  name: string;
  enabled: boolean;
  verified: boolean;
  restartRequired: boolean;
  message: string;
}

export interface PHPExtensionsResetResult {
  enabledExtensions: string[];
  disabledExtensions: string[];
  verified: boolean;
  restartRequired: boolean;
  message: string;
}

export interface PHPVersionInfo {
  id: string;
  version: string;
  label: string;
  dir: string;
  phpExePath: string;
  cgiExePath: string;
  iniPath: string;
  extDir: string;
  port: number;
  isGlobal: boolean;
  running: boolean;
  legacy: boolean;
}

export interface PHPVersionsOverview {
  globalVersionId: string;
  globalPort: number;
  phpRunning: boolean;
  versions: PHPVersionInfo[];
}

export interface PHPVersionSwitchResult {
  overview: PHPVersionsOverview;
  nginxValidated: boolean;
  nginxReloaded: boolean;
  message: string;
}

export interface DomainPHPVersionResult {
  project: Project;
  projects: Project[];
  overview: PHPVersionsOverview;
  nginxValidated: boolean;
  nginxReloaded: boolean;
  message: string;
}
