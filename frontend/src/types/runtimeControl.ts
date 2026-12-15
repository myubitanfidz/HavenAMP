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
