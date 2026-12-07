export type MessageType =
  | "sas-init"
  | "sas-reveal"
  | "sas-result"
  | "bundle-request"
  | "bundle-offer"
  | "bundle-ready"
  | "bundle-done"
  | "bundle-closed"
  | "pake"
  | "pake-confirm"
  | "pake-select"
  | "ssh-authorize"
  | "ssh-offer"
  | "externalip"
  | "finished"
  | "error"
  | "close-recipient"
  | "close-sender"
  | "recipientready"
  | "fileinfo";

export interface CrocMessage {
  t: MessageType;
  v?: number;
  m?: string;
  b?: Uint8Array;
  b2?: Uint8Array;
  n?: number;
  f?: string[];
}

export interface WireFileInfo {
  n?: string;
  fr?: string;
  fs?: string;
  h?: string;
  s?: number;
  m?: string;
  c?: boolean;
  e?: boolean;
  sy?: string;
  md?: number;
  tf?: boolean;
  ig?: boolean;
  p?: boolean;
}

export interface SenderInfoWire {
  FilesToTransfer: WireFileInfo[] | null;
  EmptyFoldersToTransfer: WireFileInfo[] | null;
  TotalNumberFolders: number;
  MachineID: string;
  Ask: boolean;
  SendingText: boolean;
  NoCompress: boolean;
  HashAlgorithm: string;
  ReconnectVersion?: number;
  NextReconnectRoom?: string;
  Features?: string[];
  BundleLimits?: import("./bundle").BundleLimits;
}

export interface RemoteFileRequestWire {
  CurrentFileChunkRanges: number[] | null;
  FilesToTransferCurrentNum: number;
  MachineID: string;
  ReconnectVersion: number;
  Features?: string[];
}

export interface OfferedFile {
  name: string;
  folder: string;
  path: string;
  size: number;
  hash: Uint8Array;
  modified?: string;
  mode?: number;
  compressed?: boolean;
  bundleEligible?: boolean;
}

export interface TransferOffer {
  kind: "files" | "text";
  files: OfferedFile[];
  emptyFolders: string[];
  totalSize: number;
  senderMachineID: string;
  noCompress: boolean;
  perFileCompression: boolean;
  bundleLimits?: import("./bundle").BundleLimits;
}

export const maxTextTransferBytes = 1024 * 1024;

export interface PreparedFile {
  file: File;
  name: string;
  size: number;
  hash: Uint8Array;
  modified: string;
  compressed?: boolean;
}

export interface TransferSettings {
  pake?: import("./pake-mode").PakeMode;
  gatewayURL: string;
  relayAddresses: string[];
  relayCandidates?: string[];
  relayPassword: string;
  storeAPI: string;
}

export interface FileProgress {
  fileIndex: number;
  fileCount: number;
  fileName: string;
  fileBytes: number;
  fileSize: number;
  totalBytes: number;
  totalSize: number;
}

export interface SASChallenge {
  format: "B256";
  sessionID: string;
  words: [string, string];
}

export interface TransferCallbacks {
  onVerifySAS?(challenge: SASChallenge, signal: AbortSignal): Promise<boolean>;
  onConnectionPhase?(phase: "waiting" | "connected"): void;
  onStatus?(status: string): void;
  onProgress?(progress: FileProgress): void;
  onFileComplete?(fileName: string): void;
}

export interface WritablePayload {
  writeAt(position: number, bytes: Uint8Array): Promise<void>;
}

export interface ReceivePayload extends WritablePayload {
  finalize(): Promise<void>;
  hash(
    algorithm?: "xxhash" | "sha256",
    signal?: AbortSignal,
  ): Promise<Uint8Array>;
  abort(): Promise<void>;
}

export interface ReceiveSink extends ReceivePayload {
  commit(): Promise<void>;
}

export interface ReceiveDestination {
  createEmptyFolder(path: string): Promise<void>;
  openFile(file: OfferedFile, signal?: AbortSignal): Promise<ReceiveSink>;
}

export interface ReceiveCallbacks extends TransferCallbacks {
  onOffer(offer: TransferOffer): Promise<ReceiveDestination | false>;
}
