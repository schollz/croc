import { useSASVerification } from "./SASVerification";
import { ToggleOption } from "./ToggleOption";
import { SendContentTabs } from "./SendContentTabs";
import { readTransferPreferences, rememberTransferPreference } from "./transfer-preferences";
import {
  lazy,
  Suspense,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  AlertTriangle,
  ArrowRight,
  Check,
  Copy,
  Download,
  File as FileIcon,
  Heart,
  MessageSquareText,
  SquareTerminal,
  Upload,
  X,
} from "lucide-react";
import crocIllustration from "./assets/croc.jpg?inline";
import {
  trackTransferEvent,
  transferEvents,
} from "./analytics";
import { errorMessage, formatBytes } from "./protocol/bytes";
import { generateCode, generateLetterCode } from "./codephrase";
import {
  FileHashCache,
  type FileHashAlgorithm,
} from "./protocol/hash";
import {
  prepareFiles,
  prepareText,
  receiveFiles,
  sendFiles,
} from "./protocol/client";
import {
  formatStoredCLIToken,
  inspectStoredTransfer,
  isStoredShareValue,
  parseStoredShare,
  prepareStoredFiles,
  receiveStoredTransfer,
  revokeStoredTransfer,
  uploadStoredFiles,
  type StoredSettings,
  type StoredUploadResult,
} from "./protocol/stored";
import {
  TextDestination,
  chooseStoredReceiveDestination,
  chooseReceiveDestination,
} from "./protocol/storage";
import type {
  FileProgress,
  ReceiveCallbacks,
  ReceiveDestination,
  TransferOffer,
  TransferSettings,
} from "./protocol/types";
import { maxTextTransferBytes } from "./protocol/types";
import {
  formatEta,
  TransferEstimator,
  type TransferEstimate,
} from "./progress";
import {
  formatStoredExpiration,
  StoredExpirationControl,
  StoredShareCard,
  storedExpirationParts,
  storedExpirationSeconds,
  maxStoredExpirationSeconds,
  type SendMode,
} from "./stored-ui";
import { makeDirectReceiveURL, ShareQRCode } from "./share-qr";
import {
  clearBestRelayOnConnectionError,
  generateCodeForRelay,
  RelayPreloader,
} from "./public-relay";
import {
  assetArchitectureLabel,
  assetsForPlatform,
  detectArchitecture,
  detectPlatform,
  fetchLatestRelease,
  latestReleasePage,
  preferredAsset,
  type DetectedArchitecture,
  type GitHubRelease,
} from "./releases";
import { blogPosts, getHomeBlogPosts } from "./blog-posts";
import { TaskSwitcher, taskFromHash, useTaskNavigation } from "./TaskLauncher";

type Activity = "idle" | "working" | "done" | "error";
type Theme = "dark" | "light";
type CopyState = "idle" | "copied" | "error";
type SendContent = "files" | "text";
const SSHPanel = lazy(() => import("./SSHPanel"));

function sendHashAlgorithm(mode: SendMode): FileHashAlgorithm {
  return mode === "stored" ? "sha256" : "xxhash";
}

const runtimeSettings = window.__CROC_RUNTIME_CONFIG__ ?? {};
const requestedReceiveCode =
  new URLSearchParams(window.location.search).get("code")?.trim() ?? "";
const requestedRelay = new URLSearchParams(window.location.search).get("relay") ?? undefined;
const requestedStoredURL = /^\/s\/[A-Za-z0-9_-]{22}$/.test(
  window.location.pathname,
)
  ? window.location.href
  : "";
const requestedReceiveValue = requestedReceiveCode || requestedStoredURL;
const receiveOnly = requestedReceiveValue !== "";
const storeRuntime = runtimeSettings.store ?? {};
const storeEnabled = storeRuntime.enabled === true;
const storeMaxTransferBytes = storeRuntime.maxTransferBytes || 1024 ** 3;
const storeMaxFiles = storeRuntime.maxFiles || 100;
const storeMaxDownloads = storeRuntime.maxDownloads || 1;
const storeMaxExpiresSeconds =
  Number.isSafeInteger(storeRuntime.maxExpiresSeconds) &&
  (storeRuntime.maxExpiresSeconds ?? 0) >= 60
    ? Math.min(storeRuntime.maxExpiresSeconds!, maxStoredExpirationSeconds)
    : 0;
const configuredStoreExpiresSeconds =
  Number.isSafeInteger(storeRuntime.expiresSeconds) &&
  (storeRuntime.expiresSeconds ?? 0) >= 60
    ? Math.min(storeRuntime.expiresSeconds!, maxStoredExpirationSeconds)
    : storeMaxExpiresSeconds > 0
      ? Math.min(24 * 60 * 60, storeMaxExpiresSeconds)
      : 24 * 60 * 60;
const storeExpiresSeconds =
  storeMaxExpiresSeconds > 0
    ? Math.min(configuredStoreExpiresSeconds, storeMaxExpiresSeconds)
    : configuredStoreExpiresSeconds;
const crocRepository = "https://github.com/schollz/croc";
const otherTools = [
  {
    description: "local weather, minus clutter",
    href: "https://wthrtxt.com",
    name: "wthrtxt",
  },
  {
    description: "write, read anywhere",
    href: "https://cowyo.com",
    name: "cowyo",
  },
  {
    description: "yes/no alerts when websites change",
    href: "https://yesnotice.com",
    name: "yesnotice",
  },
  {
    description: "find a piano wherever you are",
    href: "https://pianos.pub",
    name: "pianos.pub",
  },
  {
    description: "strange roadside detours",
    href: "https://makemydrivefun.com",
    name: "makemydrivefun",
  },
  {
    description: "claymation in browsers",
    href: "https://makestopmotion.com",
    name: "makestopmotion",
  },
];

type HomeReview = {
  author: { name: string };
  datePublished: string;
  reviewBody: string;
  reviewRating: { ratingValue: number };
};

type HomeReviewData = {
  ratingValue: number;
  reviewCount: number;
  reviews: HomeReview[];
};

function readHomeReviewData(): HomeReviewData | undefined {
  const element = document.querySelector<HTMLScriptElement>(
    'script[type="application/ld+json"][data-croc-home="true"]',
  );
  if (!element?.textContent) return undefined;

  try {
    const data = JSON.parse(element.textContent) as {
      aggregateRating?: { ratingValue?: unknown; reviewCount?: unknown };
      review?: Array<{
        author?: { name?: unknown };
        datePublished?: unknown;
        reviewBody?: unknown;
        reviewRating?: { ratingValue?: unknown };
      }>;
    };
    const ratingValue = Number(data.aggregateRating?.ratingValue);
    const reviewCount = Number(data.aggregateRating?.reviewCount);
    const reviews = (data.review ?? []).filter(
      (review): review is HomeReview =>
        typeof review.author?.name === "string" &&
        typeof review.datePublished === "string" &&
        /^\d{4}-\d{2}(?:-\d{2})?$/.test(review.datePublished) &&
        typeof review.reviewBody === "string" &&
        typeof review.reviewRating?.ratingValue === "number" &&
        Number.isFinite(review.reviewRating.ratingValue),
    );

    if (
      !Number.isFinite(ratingValue) ||
      !Number.isFinite(reviewCount) ||
      reviews.length !== reviewCount
    ) {
      return undefined;
    }

    return { ratingValue, reviewCount, reviews };
  } catch {
    return undefined;
  }
}

const homeReviewData = readHomeReviewData();
const homeReviewDateFormatter = new Intl.DateTimeFormat("en-US", {
  day: "numeric",
  month: "short",
  timeZone: "UTC",
  year: "numeric",
});
const homeReviewMonthFormatter = new Intl.DateTimeFormat("en-US", {
  month: "short",
  timeZone: "UTC",
  year: "numeric",
});

function formatHomeReviewDate(value: string) {
  const formatter = value.length === 7
    ? homeReviewMonthFormatter
    : homeReviewDateFormatter;
  const normalizedValue = value.length === 7 ? `${value}-01` : value;
  return formatter.format(new Date(`${normalizedValue}T00:00:00Z`));
}

function homeReviewStars(value: number) {
  const filled = Math.max(0, Math.min(5, Math.round(value)));
  return `${"★".repeat(filled)}${"☆".repeat(5 - filled)}`;
}

const defaultSettings: TransferSettings = {
  gatewayURL:
    runtimeSettings.gatewayURL ||
    import.meta.env.VITE_CROC_GATEWAY_URL ||
    "/ws",
  relayAddresses:
    runtimeSettings.relayAddresses?.filter(Boolean) ||
    import.meta.env.VITE_CROC_RELAY_ADDRESSES?.split(",")
      .map((address) => address.trim())
      .filter(Boolean) || [],
  relayCandidates: runtimeSettings.relayCandidates ?? [],
  relayPassword:
    runtimeSettings.relayPassword ||
    import.meta.env.VITE_CROC_RELAY_PASSWORD ||
    "pass123",
  storeAPI: "/api/v1/store",
};

function storedValue(key: string, fallback: string) {
  try {
    return localStorage.getItem(key) || fallback;
  } catch {
    return fallback;
  }
}

function restoreStoredUpload() {
  if (!storeEnabled) return undefined;
  try {
    let restored: StoredUploadResult | undefined;
    for (let index = 0; index < sessionStorage.length; index += 1) {
      const storageKey = sessionStorage.key(index);
      if (!storageKey?.startsWith("croc-store-upload:")) continue;
      try {
        const raw = sessionStorage.getItem(storageKey);
        if (!raw) continue;
        const receipt = JSON.parse(raw) as {
          browserURL?: string;
          uploadToken?: string;
          expiresAt?: string;
          downloads?: number;
        };
        const expiresAt = new Date(receipt.expiresAt ?? "");
        if (
          !receipt.browserURL ||
          !receipt.uploadToken ||
          !Number.isFinite(expiresAt.getTime()) ||
          expiresAt.getTime() <= Date.now()
        ) {
          throw new Error("expired or invalid stored-upload receipt");
        }
        const share = parseStoredShare(receipt.browserURL);
        const candidate: StoredUploadResult = {
          share,
          uploadToken: receipt.uploadToken,
          expiresAt: expiresAt.toISOString(),
          browserURL: receipt.browserURL,
          cliToken: formatStoredCLIToken(share),
          downloads:
            Number.isSafeInteger(receipt.downloads) &&
            (receipt.downloads ?? 0) > 0
              ? receipt.downloads!
              : 1,
        };
        if (
          !restored ||
          new Date(candidate.expiresAt).getTime() >
            new Date(restored.expiresAt).getTime()
        ) {
          restored = candidate;
        }
      } catch {
        sessionStorage.removeItem(storageKey);
        index -= 1;
      }
    }
    return restored;
  } catch {
    return undefined;
  }
}

function initialTheme(): Theme {
  try {
    const stored = localStorage.getItem("croc-web-theme");
    if (stored === "light" || stored === "dark") return stored;
  } catch {
    // Use the system preference.
  }
  return window.matchMedia?.("(prefers-color-scheme: light)").matches
    ? "light"
    : "dark";
}

export function ProgressBlock({
  progress,
  status,
  completed,
  startedAtMilliseconds,
  sampledAtMilliseconds,
}: {
  progress?: FileProgress;
  status: string;
  completed: boolean;
  startedAtMilliseconds?: number;
  sampledAtMilliseconds?: number;
}) {
  const estimator = useRef<TransferEstimator | null>(null);
  const [estimate, setEstimate] = useState<TransferEstimate>();
  if (!estimator.current) estimator.current = new TransferEstimator();

  useEffect(() => {
    if (!progress) {
      estimator.current?.reset();
      setEstimate(undefined);
      return;
    }
    const next = estimator.current?.update(
      progress.totalBytes,
      progress.totalSize,
      startedAtMilliseconds,
      sampledAtMilliseconds,
    );
    if (next) setEstimate(next);
  }, [
    progress?.totalBytes,
    progress?.totalSize,
    startedAtMilliseconds,
    sampledAtMilliseconds,
  ]);

  const percent =
    progress && progress.totalSize > 0
      ? Math.min(100, (progress.totalBytes / progress.totalSize) * 100)
      : 0;
  return (
    <div className="progress-block" aria-live="polite">
      <div className="progress-copy">
        <span>{status}</span>
        {progress && (
          <span>
            {formatBytes(progress.totalBytes)} / {formatBytes(progress.totalSize)}
          </span>
        )}
      </div>
      <div
        className="progress-track"
        role="progressbar"
        aria-label="Transfer progress"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={progress ? Math.round(percent) : undefined}
      >
        <span style={{ width: `${percent}%` }} />
      </div>
      {progress && (
        <>
          <div className="progress-file">
            <span>
              {progress.fileIndex + 1}/{progress.fileCount} {progress.fileName}
            </span>
            <span>{Math.round(percent)}%</span>
          </div>
          <div
            className="progress-metrics"
            aria-label={
              completed
                ? "Average transfer rate and elapsed time"
                : "Transfer rate and estimated time remaining"
            }
          >
            <div>
              <span>Rate</span>
              <strong>
                {estimate
                  ? `${formatBytes(Math.round(estimate.bytesPerSecond))}/s`
                  : completed
                    ? "—"
                    : "measuring…"}
              </strong>
            </div>
            <div>
              <span>{completed ? "Elapsed" : "ETA"}</span>
              <strong>
                {estimate
                  ? formatEta(
                      completed
                        ? estimate.elapsedMilliseconds
                        : estimate.etaMilliseconds,
                    )
                  : completed
                    ? "—"
                    : "calculating…"}
              </strong>
            </div>
          </div>
        </>
      )}
    </div>
  );
}

function StatusMessage({
  activity,
  message,
}: {
  activity: Activity;
  message: string;
}) {
  if (!message) return null;
  return (
    <p className={`status-message ${activity}`} role={activity === "error" ? "alert" : "status"}>
      {activity === "done" ? <Check aria-hidden="true" /> : null}
      {activity === "error" ? <AlertTriangle aria-hidden="true" /> : null}
      <span>{message}</span>
    </p>
  );
}

function CliDownload() {
  const [platform] = useState(detectPlatform);
  const [architecture, setArchitecture] =
    useState<DetectedArchitecture>("unknown");
  const [release, setRelease] = useState<GitHubRelease>();
  const [releaseFailed, setReleaseFailed] = useState(false);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    void detectArchitecture().then((detected) => {
      if (active) setArchitecture(detected);
    });
    void fetchLatestRelease(controller.signal)
      .then((latest) => {
        if (active) setRelease(latest);
      })
      .catch((error) => {
        if (active && !(error instanceof DOMException && error.name === "AbortError")) {
          setReleaseFailed(true);
        }
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, []);

  const matchingAssets = release
    ? assetsForPlatform(release.assets, platform)
    : [];
  const selectedAsset = preferredAsset(
    matchingAssets,
    platform,
    architecture,
  );
  const alternatives = matchingAssets.filter(
    (asset) => asset !== selectedAsset,
  );
  const platformLabel =
    platform === "other" ? "your operating system" : platform;

  return (
    <section
      id="cli-download"
      className="cli-download"
      aria-labelledby="cli-download-title"
    >
      <div>
        <h2 id="cli-download-title">Download croc for {platformLabel}.</h2>
        {platform === "other" && (
          <p>Choose the latest build for your device on GitHub.</p>
        )}
      </div>
      <div className="cli-download-actions" aria-live="polite">
        {selectedAsset && release ? (
          <a
            className="cli-download-primary"
            href={selectedAsset.browser_download_url}
          >
            <Download aria-hidden="true" />
            <span>
              Download {release.tag_name}
              <small>
                {platform} · {assetArchitectureLabel(selectedAsset)}
              </small>
            </span>
          </a>
        ) : releaseFailed || platform === "other" ? (
          <a className="cli-download-primary" href={latestReleasePage}>
            <Download aria-hidden="true" />
            <span>
              Choose a download
              <small>GitHub releases</small>
            </span>
          </a>
        ) : (
          <span className="cli-download-primary loading" aria-label="Loading latest croc release">
            <Download aria-hidden="true" />
            <span>
              Finding latest release
              <small>GitHub releases</small>
            </span>
          </span>
        )}
        <a
          className="other-releases"
          href={latestReleasePage}
          target="_blank"
          rel="noopener noreferrer"
        >
          Other releases <span aria-hidden="true">↗</span>
        </a>
        {alternatives.length > 0 && (
          <details className="cli-download-builds">
            <summary>Other {platform} builds</summary>
            <div className="cli-download-alternatives">
              {alternatives.map((asset) => (
                <a key={asset.name} href={asset.browser_download_url}>
                  {assetArchitectureLabel(asset)}
                </a>
              ))}
            </div>
          </details>
        )}
      </div>
    </section>
  );
}

function BlogTeaser() {
  return (
    <section
      className="home-blog-teaser"
      aria-labelledby="home-blog-title"
    >
      <a className="home-blog-heading" href="/blog">
        <h2 id="home-blog-title">croc docs</h2>
        <span>Read all {blogPosts.length} posts</span>
        <ArrowRight aria-hidden="true" />
      </a>
      <div className="home-blog-list">
        {getHomeBlogPosts().map((post) => (
          <a href={`/blog/${post.slug}`} key={post.slug}>
            <strong>{post.title}</strong>
            <small>{post.readingMinutes} min read</small>
            <ArrowRight aria-hidden="true" />
          </a>
        ))}
      </div>
    </section>
  );
}

function HomeReviews() {
  if (!homeReviewData) return null;

  const { ratingValue, reviewCount, reviews } = homeReviewData;

  return (
    <details className="home-reviews">
      <summary>
        <span className="home-reviews-score">
          <span aria-hidden="true">{homeReviewStars(ratingValue)}</span>
          <strong>{ratingValue}/5</strong>
          <span>
            from {reviewCount} reviewer{reviewCount === 1 ? "" : "s"}
          </span>
        </span>
        <span className="home-reviews-action">read reviews</span>
      </summary>
      <div className="home-reviews-body">
        <p>Comments from people using croc to move their files.</p>
        <ol className="home-review-list">
          {reviews.map((review, index) => (
            <li key={`${review.author.name}-${index}`}>
              <blockquote>
                <p>{review.reviewBody}</p>
                <footer>
                  <cite>{review.author.name}</cite>
                  <span className="home-review-meta">
                    <time dateTime={review.datePublished}>
                      {formatHomeReviewDate(review.datePublished)}
                    </time>
                    <span
                      className="home-review-rating"
                      aria-label={`Rated ${review.reviewRating.ratingValue} out of 5`}
                    >
                      <span aria-hidden="true">
                        {homeReviewStars(review.reviewRating.ratingValue)}
                      </span>
                    </span>
                  </span>
                </footer>
              </blockquote>
            </li>
          ))}
        </ol>
      </div>
    </details>
  );
}

export function App({ embedded = false }: { embedded?: boolean } = {}) {
  const [fileHashes] = useState(() => new FileHashCache());
  const [relayPreloader] = useState(() => new RelayPreloader());
  const restoredStoredUpload = useMemo(restoreStoredUpload, []);
  const [theme, setTheme] = useState<Theme>(initialTheme);
  const [preferences] = useState(readTransferPreferences);
  const [settings, setSettings] = useState<TransferSettings>(() => ({
    gatewayURL: storedValue("croc-web-gateway", defaultSettings.gatewayURL),
    relayAddresses: defaultSettings.relayAddresses,
    relayCandidates: defaultSettings.relayCandidates,
    relayPassword: storedValue(
      "croc-web-relay-password",
      defaultSettings.relayPassword,
    ),
    storeAPI: defaultSettings.storeAPI,
    pake:
      new URLSearchParams(window.location.search).get("pake") === "pq"
        ? "pq"
        : new URLSearchParams(window.location.search).get("pake") === "spake2"
          ? "spake2"
          : preferences.requirePQ ? "pq" : "auto",
  }));
  const [rememberPassword, setRememberPassword] = useState(() => {
    try {
      return localStorage.getItem("croc-web-remember-password") === "true";
    } catch {
      return false;
    }
  });

  const [selectedFiles, setSelectedFiles] = useState<File[]>([]);
  const [sendContent, setSendContent] = useState<SendContent>("files");
  const [sendText, setSendText] = useState("");
  const [sendMode, setSendMode] = useState<SendMode>(
    restoredStoredUpload || taskFromHash() === "store" ? "stored" : "direct",
  );
  const [sshActive, setSSHActive] = useState(false);
  const [sendCode, setSendCode] = useState("");
  const [sendRelay, setSendRelay] = useState<string>();
  const [sendConfirm, setSendConfirm] = useState(preferences.sendConfirm);
  const [receiveConfirm, setReceiveConfirm] = useState(preferences.receiveConfirm);
  const sendSAS = useSASVerification();
  const receiveSAS = useSASVerification();
  useEffect(() => { if (sendMode === "stored") setSendConfirm(false); }, [sendMode]);
  const [sendLetters, setSendLetters] = useState(preferences.scrambledCode);
  const [canSwitchSendCode, setCanSwitchSendCode] = useState(false);
  const [sendDetailsVisible, setSendDetailsVisible] = useState(false);
  const [sendActivity, setSendActivity] = useState<Activity>(restoredStoredUpload ? "done" : "idle");
  const [sendStatus, setSendStatus] = useState("");
  const [sendProgress, setSendProgress] = useState<FileProgress>();
  const [completedSend, setCompletedSend] = useState<string[]>([]);
  const [directLinkCopyState, setDirectLinkCopyState] =
    useState<CopyState>("idle");
  const [storedUpload, setStoredUpload] =
    useState<StoredUploadResult | undefined>(restoredStoredUpload);
  const [storedDownloads, setStoredDownloads] = useState(1);
  const [storedExpiration, setStoredExpiration] = useState(() =>
    storedExpirationParts(storeExpiresSeconds),
  );

  const [receiveCode, setReceiveCode] = useState(requestedReceiveValue);
  const [receiveActivity, setReceiveActivity] = useState<Activity>("idle");
  const [receiveStatus, setReceiveStatus] = useState("");
  const [receiveProgress, setReceiveProgress] = useState<FileProgress>();
  const [completedReceive, setCompletedReceive] = useState<string[]>([]);
  const [offer, setOffer] = useState<TransferOffer>();
  const [storedReceiveActive, setStoredReceiveActive] = useState(false);
  const [storedReceiveExpiresAt, setStoredReceiveExpiresAt] = useState("");
  const [receivingText, setReceivingText] = useState(false);
  const [receivedText, setReceivedText] = useState<string>();
  const [receivedTextCopyState, setReceivedTextCopyState] =
    useState<CopyState>("idle");
  const offerResolver = useRef<
    ((destination: ReceiveDestination | false) => void) | undefined
  >(undefined);

  const sendAbort = useRef<AbortController>(undefined);
  const sendRun = useRef<Promise<void>>(undefined);
  const sendAttempt = useRef(0);
  const sendConnectionPhase = useRef<"waiting" | "connected" | undefined>(undefined);
  const receiveAbort = useRef<AbortController>(undefined);
  const sendProgressStartedAt = useRef<number>(undefined);
  const receiveProgressStartedAt = useRef<number>(undefined);
  const sendProgressSampledAt = useRef<number>(undefined);
  const receiveProgressSampledAt = useRef<number>(undefined);
  const fileInput = useRef<HTMLInputElement>(null);
  const receivePanel = useRef<HTMLFormElement>(null);
  const relaySettingsDialog = useRef<HTMLDialogElement>(null);
  const directLinkCopyReset = useRef<number>(undefined);
  const receivedTextCopyReset = useRef<number>(undefined);
  const receiveOfferKind = useRef<TransferOffer["kind"]>("files");

  const navigationLocked = sendActivity === "working" || receiveActivity === "working" || sshActive;
  const [task, navigateTask, sshInvitation] = useTaskNavigation({
    defaultTask: embedded ? "home" : "send",
    initialTask: receiveOnly ? "receive" : embedded ? "home" : restoredStoredUpload ? "store" : "send",
    storeEnabled,
    locked: navigationLocked,
  });
  const sendTask = !receiveOnly && (task === "send" || task === "store");
  const receiveTask = receiveOnly || task === "receive";

  useEffect(() => {
    if (!sendTask) return;
    const nextMode = task === "store" ? "stored" : "direct";
    if (nextMode === sendMode) return;
    setSendMode(nextMode);
    if (nextMode === "stored") setSendContent("files");
    resetSendPresentation();
    if (nextMode === "stored" && storedUpload) setSendActivity("done");
  }, [task, sendTask, sendMode, storedUpload]);

  const totalSelectedSize = useMemo(
    () => selectedFiles.reduce((total, file) => total + file.size, 0),
    [selectedFiles],
  );
  const sendTextBytes = useMemo(() => new Blob([sendText]).size, [sendText]);
  const directReceiveURL = useMemo(
    () => {
      const relayHint = runtimeSettings.publicRelay &&
        settings.gatewayURL === defaultSettings.gatewayURL ? undefined : sendRelay;
      const url = new URL(makeDirectReceiveURL(sendCode, window.location.origin, relayHint));
      if (settings.pake === "pq") url.searchParams.set("pake", "pq");
      return url.toString();
    },
    [sendCode, sendRelay, settings.pake, settings.gatewayURL],
  );
  const storedSettings = useMemo<StoredSettings>(
    () => ({
      storeAPI: settings.storeAPI,
      maxTransferBytes: storeMaxTransferBytes,
      maxFiles: storeMaxFiles,
      maxDownloads: storeMaxDownloads,
      maxExpiresSeconds: storeMaxExpiresSeconds,
    }),
    [settings.storeAPI],
  );

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    document.documentElement.style.colorScheme = theme;
    document
      .querySelector('meta[name="theme-color"]')
      ?.setAttribute("content", theme === "dark" ? "#121411" : "#f2f1ec");
    try {
      localStorage.setItem("croc-web-theme", theme);
    } catch {
      // Theme persistence is optional.
    }
  }, [theme]);

  useEffect(() => {
    try {
      localStorage.setItem("croc-web-gateway", settings.gatewayURL);
      localStorage.setItem(
        "croc-web-remember-password",
        String(rememberPassword),
      );
      if (rememberPassword) {
        localStorage.setItem("croc-web-relay-password", settings.relayPassword);
      } else {
        localStorage.removeItem("croc-web-relay-password");
      }
    } catch {
      // The app still works when storage is blocked.
    }
  }, [settings, rememberPassword]);

  useEffect(() => {
    if (receiveOnly || task !== "send") return;
    const controller = new AbortController();
    void relayPreloader
      .preload(settings, { signal: controller.signal })
      .catch(() => {});
    return () => {
      controller.abort();
      relayPreloader.clear();
    };
  }, [relayPreloader, settings.gatewayURL, settings.relayAddresses, task]);

  useEffect(() => {
    fileHashes.retain(selectedFiles);
    fileHashes.prime(selectedFiles, sendHashAlgorithm(sendMode));
  }, [fileHashes, selectedFiles, sendMode]);

  useEffect(() => {
    return () => {
      if (directLinkCopyReset.current !== undefined)
        window.clearTimeout(directLinkCopyReset.current);
      if (receivedTextCopyReset.current !== undefined)
        window.clearTimeout(receivedTextCopyReset.current);
      sendAttempt.current++;
      sendAbort.current?.abort();
      receiveAbort.current?.abort();
      fileHashes.clear();
    };
  }, [fileHashes]);

  useEffect(() => {
    if (!requestedReceiveValue) return;
    if (!isStoredShareValue(requestedReceiveValue) && requestedReceiveValue.length < 6) {
      setReceiveActivity("error");
      setReceiveStatus("The croc code in this link is too short");
      return;
    }
    void startReceive();
    return () => receiveAbort.current?.abort();
  }, []);

  useEffect(() => {
    if (sendActivity !== "working" && receiveActivity !== "working") return;
    let sentinel: WakeLockSentinel | undefined;
    let cancelled = false;

    async function acquireWakeLock() {
      if (cancelled || document.visibilityState !== "visible") return;
      if (sentinel && !sentinel.released) return;
      try {
        sentinel = await navigator.wakeLock?.request("screen");
        sentinel?.addEventListener("release", () => {
          if (!cancelled) void acquireWakeLock();
        });
      } catch {}
    }

    function onVisibility() {
      if (document.visibilityState === "visible") void acquireWakeLock();
    }

    void acquireWakeLock();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      cancelled = true;
      document.removeEventListener("visibilitychange", onVisibility);
      void sentinel?.release().catch(() => {});
    };
  }, [sendActivity, receiveActivity]);

  useLayoutEffect(() => {
    if (requestedReceiveCode) {
      receivePanel.current?.scrollIntoView({ block: "start" });
    }
  }, []);

  function resetSendPresentation() {
    setSendActivity("idle");
    setSendStatus("");
    setSendProgress(undefined);
    setCompletedSend([]);
    setSendDetailsVisible(false);
  }

  function addFiles(files: File[]) {
    if (sendActivity === "working") return;
    fileHashes.prime(files, sendHashAlgorithm(sendMode));
    setSelectedFiles((current) => {
      const byName = new Map(current.map((file) => [file.name, file]));
      for (const file of files) byName.set(file.name, file);
      return [...byName.values()];
    });
    resetSendPresentation();
  }

  async function copyValue(value: string) {
    try {
      await navigator.clipboard.writeText(value);
      return true;
    } catch {
      return false;
    }
  }

  async function copyWithFeedback(
    value: string,
    setState: (state: CopyState) => void,
    reset: { current: number | undefined },
    current: () => boolean = () => true,
  ) {
    if (reset.current !== undefined) window.clearTimeout(reset.current);
    const copied = await copyValue(value);
    if (!current()) return;
    setState(copied ? "copied" : "error");
    reset.current = window.setTimeout(() => {
      setState("idle");
      reset.current = undefined;
    }, 2_000);
  }

  function rememberStoredUpload(result: StoredUploadResult) {
    setStoredUpload(result);
    try {
      sessionStorage.setItem(
        `croc-store-upload:${result.share.id}`,
        JSON.stringify({
          browserURL: result.browserURL,
          uploadToken: result.uploadToken,
          expiresAt: result.expiresAt,
          downloads: result.downloads,
        }),
      );
    } catch {
      // Revocation remains available while this component is mounted.
    }
  }

  function updateSendProgress(progress: FileProgress) {
    const sampledAt = performance.now();
    if (
      progress.totalSize > 0 &&
      progress.totalBytes === 0 &&
      sendProgressStartedAt.current === undefined
    ) {
      sendProgressStartedAt.current = sampledAt;
    }
    sendProgressSampledAt.current = sampledAt;
    setSendProgress(progress);
  }

  function updateReceiveProgress(progress: FileProgress) {
    const sampledAt = performance.now();
    if (
      progress.totalSize > 0 &&
      progress.totalBytes === 0 &&
      receiveProgressStartedAt.current === undefined
    ) {
      receiveProgressStartedAt.current = sampledAt;
    }
    receiveProgressSampledAt.current = sampledAt;
    setReceiveProgress(progress);
  }

  async function sendStored(signal: AbortSignal) {
    if (sendConfirm) throw new Error("Verification words are only supported for live transfers");
    const prepared = await prepareStoredFiles(
      selectedFiles,
      storedSettings,
      { onStatus: setSendStatus },
      signal,
      (file) => fileHashes.hash(file, "sha256"),
    );
    const result = await uploadStoredFiles({
      files: prepared,
      settings: storedSettings,
      downloads: storedDownloads,
      expiresSeconds: storedExpirationSeconds(
        storedExpiration.value,
        storedExpiration.unit,
      ),
      signal,
      callbacks: {
        onStatus: setSendStatus,
        onProgress: updateSendProgress,
      },
    });
    rememberStoredUpload(result);
  }

  async function sendDirect(
    signal: AbortSignal,
    letters: boolean,
    active: () => boolean,
  ) {
    const onStatus = (status: string) => {
      if (active()) setSendStatus(status);
    };
    const relayIndex = await relayPreloader.select(settings, {
      signal,
      onCacheState: (cached) =>
        onStatus(cached ? "Using saved relay…" : "Finding fastest relay…"),
    });
    const code = await generateCodeForRelay(
      relayIndex,
      settings.relayAddresses.length,
      letters ? generateLetterCode : generateCode,
    );
    if (!active()) return;
    setSendCode(code);
    const relay = settings.relayAddresses[relayIndex];
    setSendRelay(relay);
    const sendingText = sendContent === "text";
    const prepared = sendingText
      ? await prepareText(sendText, { onStatus }, signal)
      : await prepareFiles(
          selectedFiles,
          { onStatus },
          signal,
          (file) => fileHashes.hash(file, "xxhash"),
        );
    if (!active()) return;
    try {
      await sendFiles({
        confirm: sendConfirm,
        files: prepared,
        sendingText,
        secret: code,
        relay,
        settings,
        signal,
        callbacks: {
          onVerifySAS: sendSAS.verify,
          onConnectionPhase: (phase) => {
            if (!active()) return;
            sendConnectionPhase.current = phase;
            setCanSwitchSendCode(phase === "waiting");
          },
          onStatus,
          onProgress: (progress) => {
            if (active()) updateSendProgress(progress);
          },
          onFileComplete: (name) => {
            if (active()) setCompletedSend((current) => [...current, name]);
          },
        },
      });
    } catch (error) {
      if (active() && clearBestRelayOnConnectionError(error)) relayPreloader.clear();
      throw error;
    }
  }

  async function startSend(letters = sendLetters) {
    const previous = sendRun.current;
    const attempt = ++sendAttempt.current;
    sendAbort.current?.abort();
    const controller = new AbortController();
    const current = () => sendAttempt.current === attempt;
    const active = () => current() && !controller.signal.aborted;
    const currentSendMode = sendMode;
    sendConnectionPhase.current = undefined;
    setCanSwitchSendCode(false);
    if (currentSendMode === "direct") {
      if (directLinkCopyReset.current !== undefined) {
        window.clearTimeout(directLinkCopyReset.current);
        directLinkCopyReset.current = undefined;
      }
      setDirectLinkCopyState("idle");
      setSendCode("");
      setSendRelay(undefined);
      setSendDetailsVisible(true);
    }
    sendAbort.current = controller;
    setSendActivity("working");
    setSendStatus(
      currentSendMode === "direct" && sendContent === "text"
        ? "Preparing text…"
        : "Preparing files…",
    );
    setSendProgress(undefined);
    sendProgressStartedAt.current = undefined;
    sendProgressSampledAt.current = undefined;
    setCompletedSend([]);
    setStoredUpload(undefined);
    const pending = (async () => {
      try {
        // A replacement must wait for the old session's sockets and crypto
        // contexts to close before joining its new room.
        await previous;
        if (controller.signal.aborted) throw controller.signal.reason;
        if (!current()) return;
        await (currentSendMode === "stored"
          ? sendStored(controller.signal)
          : sendDirect(controller.signal, letters, active));
        if (!active()) return;
        trackTransferEvent(
          currentSendMode === "stored"
            ? transferEvents.sendWithStorage
            : transferEvents.sendDirect,
        );
        setSendActivity("done");
        setSendStatus(
          currentSendMode === "stored"
            ? "Encrypted upload ready to share"
            : sendContent === "text"
              ? "Text arrived safely"
              : "All files arrived safely",
        );
      } catch (error) {
        if (!current()) return;
        if (controller.signal.aborted) {
          setSendActivity("idle");
          setSendStatus("Transfer cancelled");
        } else {
          setSendActivity("error");
          setSendStatus(errorMessage(error));
        }
      } finally {
        if (current()) {
          sendConnectionPhase.current = undefined;
          setCanSwitchSendCode(false);
        }
      }
    })();
    sendRun.current = pending;
    await pending;
  }

  function switchSendCode(letters: boolean) {
    // Check the ref too: a recipient may have connected before React has
    // rendered the disabled checkbox.
    if (sendConnectionPhase.current !== "waiting") return;
    rememberTransferPreference("scrambledCode", letters);
    setSendLetters(letters);
    void startSend(letters);
  }

  function setRequirePostQuantum(checked: boolean) {
    setSettings(current => ({ ...current, pake: checked ? "pq" : "auto" }));
    rememberTransferPreference("requirePQ", checked);
  }

  function receiveCallbacks(signal: AbortSignal): ReceiveCallbacks {
    const active = () => !signal.aborted && receiveAbort.current?.signal === signal;
    return {
      onVerifySAS: receiveSAS.verify,
      onStatus: (status) => {
        if (active()) setReceiveStatus(status);
      },
      onProgress: (progress) => {
        if (active()) updateReceiveProgress(progress);
      },
      onFileComplete: (name) => {
        if (!active()) return;
        if (receiveOfferKind.current !== "text") {
          setCompletedReceive((current) => [...current, name]);
        }
      },
      onOffer: (incoming) =>
        new Promise((resolve) => {
          if (!active()) {
            resolve(false);
            return;
          }
          const abort = () => finish(false);
          const finish = (destination: ReceiveDestination | false) => {
            signal.removeEventListener("abort", abort);
            resolve(destination);
          };
          signal.addEventListener("abort", abort, { once: true });
          receiveOfferKind.current = incoming.kind;
          setReceivingText(incoming.kind === "text");
          offerResolver.current = finish;
          setOffer(incoming);
        }),
    };
  }

  async function receiveStored(signal: AbortSignal) {
    setStoredReceiveActive(true);
    const share = parseStoredShare(receiveCode);
    setReceiveStatus("Opening stored link…");
    const inspection = await inspectStoredTransfer(
      share,
      storedSettings,
      signal,
      (status) => {
        if (!signal.aborted) setReceiveStatus(status);
      },
    );
    if (signal.aborted) throw new DOMException("Transfer cancelled", "AbortError");
    setStoredReceiveExpiresAt(inspection.expiresAt ?? "");
    const remaining = await receiveStoredTransfer({
      inspection,
      settings: storedSettings,
      signal,
      callbacks: receiveCallbacks(signal),
    });
    window.history.replaceState({}, "", "/");
    return remaining;
  }

  async function receiveDirect(signal: AbortSignal) {
    return receiveFiles({
      confirm: receiveConfirm,
      secret: receiveCode.trim(),
      relay: requestedRelay,
      settings,
      signal,
      callbacks: receiveCallbacks(signal),
    });
  }

  async function startReceive() {
    receiveAbort.current?.abort();
    const controller = new AbortController();
    receiveAbort.current = controller;
    setReceiveActivity("working");
    setReceiveStatus("Connecting…");
    setReceiveProgress(undefined);
    receiveProgressStartedAt.current = undefined;
    receiveProgressSampledAt.current = undefined;
    setCompletedReceive([]);
    setOffer(undefined);
    setStoredReceiveActive(false);
    setStoredReceiveExpiresAt("");
    setReceivingText(false);
    setReceivedText(undefined);
    setReceivedTextCopyState("idle");
    receiveOfferKind.current = "files";
    try {
      const stored = isStoredShareValue(receiveCode);
      let remaining: number | undefined;
      let directOffer: TransferOffer | undefined;
      if (stored) {
        remaining = await receiveStored(controller.signal);
      } else {
        directOffer = await receiveDirect(controller.signal);
      }
      if (receiveAbort.current !== controller || controller.signal.aborted) return;
      trackTransferEvent(transferEvents.receive);
      setOffer(undefined);
      setReceiveActivity("done");
      setReceiveStatus(
        stored
          ? remaining === 0
            ? "All files received and verified; stored ciphertext removed"
            : `All files received and verified; ${remaining} ${
                remaining === 1 ? "download remains" : "downloads remain"
              }`
          : directOffer?.kind === "text"
            ? "Text received and verified"
            : "All files received and verified",
      );
    } catch (error) {
      if (receiveAbort.current !== controller) return;
      setOffer(undefined);
      offerResolver.current = undefined;
      if (controller.signal.aborted) {
        setReceiveActivity("idle");
        setReceiveStatus("Transfer cancelled");
      } else {
        setReceiveActivity("error");
        setReceiveStatus(errorMessage(error));
      }
    }
  }

  async function revokeCurrentStoredUpload() {
    if (!storedUpload) return;
    setSendActivity("working");
    setSendStatus("Revoking encrypted upload…");
    try {
      await revokeStoredTransfer(
        storedUpload.share,
        storedUpload.uploadToken,
        storedSettings,
      );
      try {
        sessionStorage.removeItem(`croc-store-upload:${storedUpload.share.id}`);
      } catch {
        // The remote revocation still succeeded.
      }
      setStoredUpload(undefined);
      setSendActivity("done");
      setSendStatus("Stored transfer revoked");
    } catch (error) {
      setSendActivity("error");
      setSendStatus(errorMessage(error));
    }
  }

  async function acceptOffer() {
    if (!offer || !offerResolver.current) return;
    try {
      const destination =
        offer.kind === "text"
          ? new TextDestination(setReceivedText)
          : storedReceiveActive
            ? await chooseStoredReceiveDestination(offer)
            : await chooseReceiveDestination(offer);
      const resolve = offerResolver.current;
      offerResolver.current = undefined;
      setOffer(undefined);
      resolve(destination);
    } catch (error) {
      if (error instanceof DOMException && error.name === "AbortError") return;
      setReceiveActivity("error");
      setReceiveStatus(errorMessage(error));
      offerResolver.current?.(false);
      offerResolver.current = undefined;
      setOffer(undefined);
    }
  }

  const sendBusy = sendActivity === "working";
  const receiveBusy = receiveActivity === "working";
  const storedShareReady =
    sendMode === "stored" && sendActivity === "done" && storedUpload !== undefined;
  const Shell = embedded ? "div" : "main";
  const BrandHeading = embedded ? "h2" : "h1";

  return (
    <>
      <Shell className={`site-shell${embedded ? " docs-transfer-header" : ""}`}>
      <aside className="donation-banner" aria-label="Support croc">
        <div className="donation-copy">
          <Heart aria-hidden="true" />
          <p>
            <strong>I personally pay $320/month to keep croc free.</strong>{" "}
            <span className="donation-detail">
              Even $1 counts toward keeping croc free.
            </span>
          </p>
        </div>
        <a
          href="https://github.com/sponsors/schollz"
          target="_blank"
          rel="noopener noreferrer"
        >
          Donate $1
        </a>
      </aside>

      <header className="site-header">
        <a className="brand-link" href="/" aria-label="Go to croc home">
          <img
            className="brand-illustration"
            src={crocIllustration}
            width="408"
            height="196"
            alt="Hand-drawn green crocodile floating in blue water"
          />
        </a>
        <div>
          <BrandHeading className="site-title">
            {embedded
              ? "croc: end-to-end encrypted transfers."
              : receiveTask
              ? "Receive files, secured end-to-end."
              : task === "ssh"
                ? "Join a terminal, secured end-to-end."
                : "croc: end-to-end encrypted transfers."}
          </BrandHeading>
        </div>
      </header>

      {!receiveOnly && (
        <TaskSwitcher
          task={task}
          storeEnabled={storeEnabled}
          disabled={navigationLocked}
          onSelect={(next) => navigateTask(embedded && task === next ? "home" : next)}
        />
      )}

      {(sendTask || receiveTask) && (
        <section
          className={`transfer-grid task-workspace${receiveOnly ? " receive-only" : ""}`}
          aria-label="File transfer controls"
        >
        {sendTask && (
          <article id="send-panel" className="panel send-panel">
          <div className="panel-heading">
            <span className="step">
              <Upload aria-hidden="true" />
            </span>
            <div>
              {sendMode === "stored" ? <h2>Store files</h2> : (
                <SendContentTabs
                  value={sendContent}
                  disabled={sendBusy}
                  onChange={(content) => {
                    if (content === sendContent) return;
                    setSendContent(content);
                    resetSendPresentation();
                  }}
                />
              )}
              {sendBusy ? (
                <p>
                  {sendMode === "direct" && sendContent === "text"
                    ? `Text · ${formatBytes(sendTextBytes)}`
                    : `${selectedFiles.length} ${selectedFiles.length === 1 ? "file" : "files"} · ${formatBytes(totalSelectedSize)}`}
                </p>
              ) : sendMode === "stored" && (
                <p>
                  {`Upload encrypted files for ${formatStoredExpiration(
                    storedExpiration.value,
                    storedExpiration.unit,
                  )} or ${storedDownloads} ${
                    storedDownloads === 1 ? "download" : "downloads"
                  }.`}
                </p>
              )}
            </div>
          </div>

          {sendBusy && (sendContent === "files" || sendMode === "stored") && (
            <ul className="file-list send-active-files">
              {selectedFiles.map((file) => (
                <li key={file.name}>
                  <FileIcon aria-hidden="true" />
                  <span className="file-name">{file.name}</span>
                  <span>{formatBytes(file.size)}</span>
                </li>
              ))}
            </ul>
          )}

          {sendBusy && !sendProgress && (
            <div className="send-waiting-status" role="status" aria-live="polite">
              <h3>{sendStatus}</h3>
              {sendMode === "direct" && canSwitchSendCode && (
                <p>Share the link below. Keep this tab open.</p>
              )}
            </div>
          )}

          {sendSAS.panel}

          {!sendBusy && (
            <div id="send-content-panel" role={sendMode === "direct" ? "tabpanel" : undefined} aria-labelledby={sendMode === "direct" ? `send-content-${sendContent}-tab` : undefined}>
          {sendContent === "files" || sendMode === "stored" ? (
            <>
              <button
                className="drop-zone"
                type="button"
                disabled={sendBusy}
                onClick={() => fileInput.current?.click()}
                onDragOver={(event) => {
                  event.preventDefault();
                  event.currentTarget.dataset.dragging = "true";
                }}
                onDragLeave={(event) => {
                  delete event.currentTarget.dataset.dragging;
                }}
                onDrop={(event) => {
                  event.preventDefault();
                  delete event.currentTarget.dataset.dragging;
                  addFiles([...event.dataTransfer.files]);
                }}
              >
                <span>Choose files</span>
                <small>
                  <span className="drop-desktop-copy">or drop them here</span>
                  <span className="drop-mobile-copy">Select from this device</span>
                </small>
                <input
                  ref={fileInput}
                  type="file"
                  multiple
                  tabIndex={-1}
                  onChange={(event) => {
                    addFiles([...(event.target.files ?? [])]);
                    event.target.value = "";
                  }}
                />
              </button>

              <div className="selection-summary">
                <span>
                  {selectedFiles.length} file{selectedFiles.length === 1 ? "" : "s"}
                </span>
                <span>{formatBytes(totalSelectedSize)}</span>
              </div>
              {selectedFiles.length > 0 && (
                <ul className="file-list selected-list">
                  {selectedFiles.map((file) => (
                    <li key={file.name}>
                      <FileIcon aria-hidden="true" />
                      <span className="file-name">{file.name}</span>
                      <span>{formatBytes(file.size)}</span>
                      <button
                        className="list-action"
                        type="button"
                        aria-label={`Remove ${file.name}`}
                        disabled={sendBusy}
                        onClick={() =>
                          setSelectedFiles((current) =>
                            current.filter((candidate) => candidate !== file),
                          )
                        }
                      >
                        <X />
                      </button>
                    </li>
                  ))}
                </ul>
              )}

            </>
          ) : (
            <div className="text-composer">
              <label className="visually-hidden" htmlFor="send-text">
                Text to send
              </label>
              <textarea
                id="send-text"
                value={sendText}
                disabled={sendBusy}
                placeholder="Paste a URL or short message"
                spellCheck={true}
                aria-invalid={sendTextBytes > maxTextTransferBytes}
                aria-describedby="send-text-size"
                onChange={(event) => {
                  setSendText(event.target.value);
                  resetSendPresentation();
                }}
              />
              <div className="text-composer-meta">
                <span
                  id="send-text-size"
                  className={sendTextBytes > maxTextTransferBytes ? "error" : ""}
                  role={sendTextBytes > maxTextTransferBytes ? "alert" : undefined}
                >
                  {formatBytes(sendTextBytes)} / 1 MiB
                  {sendTextBytes > maxTextTransferBytes ? " — too large" : ""}
                </span>
              </div>

            </div>
          )}

            </div>
          )}

          {sendMode === "direct" && sendDetailsVisible && (
            <>
              <div className="direct-share-controls">
                {sendCode.trim().length >= 6 && (
                  <div className="direct-share-link">
                    <label htmlFor="direct-browser-link">Share link</label>
                    <div className="direct-share-row">
                      <input
                        id="direct-browser-link"
                        readOnly
                        value={directReceiveURL}
                      />
                      <button
                        className={`secondary-button ${directLinkCopyState}`}
                        type="button"
                        aria-label={
                          directLinkCopyState === "copied"
                            ? "Link copied"
                            : directLinkCopyState === "error"
                              ? "Link copy failed"
                              : "Copy link"
                        }
                        onClick={() => {
                          const attempt = sendAttempt.current;
                          void copyWithFeedback(
                            directReceiveURL,
                            setDirectLinkCopyState,
                            directLinkCopyReset,
                            () => sendAttempt.current === attempt,
                          );
                        }}
                      >
                        {directLinkCopyState === "copied" ? <Check /> : <Copy />}
                        <span role="status" aria-live="polite">
                          {directLinkCopyState === "copied"
                            ? "Copied"
                            : directLinkCopyState === "error"
                              ? "Copy failed"
                              : "Copy"}
                        </span>
                      </button>
                    </div>
                  </div>
                )}
                <ShareQRCode
                  value={directReceiveURL}
                  disabled={sendCode.trim().length < 6}
                  description="Scan with a phone to open the receive page. Keep this browser open while the direct transfer runs."
                />
              </div>
              <p className="field-help">Open this link in a browser or paste it into croc.</p>

            </>
          )}

          {sendMode === "direct" && (
            <div className="transfer-options" role="group" aria-label="Send options">
              <ToggleOption
                label="Require confirmation"
                checked={sendConfirm}
                disabled={sendBusy}
                onChange={(checked) => {
                  setSendConfirm(checked);
                  rememberTransferPreference("sendConfirm", checked);
                }}
              />
              <ToggleOption
                label="Require post-quantum key exchange (experimental)"
                text="Require post-quantum"
                hint="(experimental)"
                checked={settings.pake === "pq"}
                disabled={sendBusy || receiveBusy}
                onChange={setRequirePostQuantum}
              />
              <div hidden>
                <ToggleOption
                  label="Scrambled code"
                  description="Replace the three-word code with random letter groups."
                  checked={sendLetters}
                  disabled={sendDetailsVisible && !canSwitchSendCode}
                  onChange={(checked) => {
                    if (sendDetailsVisible) switchSendCode(checked);
                    else {
                      setSendLetters(checked);
                      rememberTransferPreference("scrambledCode", checked);
                    }
                  }}
                />
              </div>
            </div>
          )}

          {sendMode === "stored" && !sendBusy && !storedUpload && (
            <>
              <StoredExpirationControl
                value={storedExpiration.value}
                unit={storedExpiration.unit}
                maxExpiresSeconds={storeMaxExpiresSeconds}
                disabled={sendBusy}
                onChange={(value, unit) =>
                  setStoredExpiration({ value, unit })
                }
              />
              <label className="field-label" htmlFor="stored-downloads">
                Verified downloads
              </label>
              <input
                id="stored-downloads"
                type="number"
                min={1}
                max={storeMaxDownloads}
                step={1}
                value={storedDownloads}
                disabled={sendBusy}
                onChange={(event) => {
                  const next = Number(event.target.value);
                  if (Number.isSafeInteger(next)) {
                    setStoredDownloads(
                      Math.max(1, Math.min(storeMaxDownloads, next)),
                    );
                  }
                }}
              />
              <p className="field-help stored-privacy-note">
                Files and names are encrypted in this browser. The server never
                receives the decryption key.
              </p>
            </>
          )}

          {storedShareReady && storedUpload && (
            <StoredShareCard
              upload={storedUpload}
              onCopy={copyValue}
              onRevoke={() => void revokeCurrentStoredUpload()}
            />
          )}

          {!storedShareReady && (
            <>
              {sendProgress ? (
                <ProgressBlock
                  progress={sendProgress}
                  status={sendStatus}
                  completed={sendActivity === "done"}
                  startedAtMilliseconds={sendProgressStartedAt.current}
                  sampledAtMilliseconds={sendProgressSampledAt.current}
                />
              ) : !sendBusy ? (
                <StatusMessage activity={sendActivity} message={sendStatus} />
              ) : null}
              {completedSend.length > 0 && sendContent !== "text" && (
                <p className="completed-count">
                  <Check /> {completedSend.length} verified
                </p>
              )}
            </>
          )}

          {!storedShareReady && (
            sendBusy ? (
              <button
                className="secondary-button send-cancel-button"
                type="button"
                onClick={(event) => {
                  event.preventDefault();
                  sendAbort.current?.abort();
                }}
              >
                Cancel transfer
              </button>
            ) : (
              <button
                className="primary-button"
                type="button"
                disabled={
                  sendMode === "direct" && sendContent === "text"
                    ? sendTextBytes === 0 || sendTextBytes > maxTextTransferBytes
                    : selectedFiles.length === 0 ||
                      (sendMode === "stored" &&
                        (selectedFiles.length > storeMaxFiles ||
                          totalSelectedSize > storeMaxTransferBytes))
                }
                onClick={() => void startSend()}
              >
                {sendMode === "direct" && sendContent === "text" ? (
                  <>
                    <MessageSquareText /> Send text
                  </>
                ) : (
                  <>
                    <Upload /> {sendMode === "stored" ? "Store" : "Send"}
                    {selectedFiles.length > 1
                      ? ` ${selectedFiles.length} files`
                      : " file"}
                  </>
                )}
              </button>
            )
          )}
          </article>
        )}

        {receiveTask && (
        <form
          id="receive"
          ref={receivePanel}
          className="panel receive-panel"
          onSubmit={(event) => {
            event.preventDefault();
            if (receiveBusy || receiveCode.trim().length < 6) return;
            void startReceive();
          }}
        >
          <div className="panel-heading">
            <span className="step">
              <Download aria-hidden="true" />
            </span>
            <div>
              <h2>Receive</h2>
              {!receiveOnly && (
                <p>
                  Enter a croc code or encrypted stored link. Review before saving
                  or displaying.
                </p>
              )}
            </div>
          </div>

          {receiveSAS.panel}

          {!receiveOnly && (
            <>
              <label className="field-label" htmlFor="receive-code">
                Croc code or stored link
              </label>
              <input
                id="receive-code"
                value={receiveCode}
                disabled={receiveBusy}
                placeholder="word-word-word or encrypted link"
                spellCheck={false}
                autoComplete="off"
                autoCapitalize="none"
                autoCorrect="off"
                enterKeyHint="go"
                onChange={(event) => setReceiveCode(event.target.value.replace(/\s+/g, '-'))}
              />
              <p className="field-help">
                Paste or type the code, stored link, or CLI token, then press Enter
                or select Receive.
              </p>
            </>
          )}

          {!storedReceiveActive && (
            <div className="transfer-options" role="group" aria-label="Receive options">
              <ToggleOption
                label="Require confirmation"
                checked={receiveConfirm}
                disabled={receiveBusy}
                onChange={(checked) => {
                  setReceiveConfirm(checked);
                  rememberTransferPreference("receiveConfirm", checked);
                }}
              />
              <ToggleOption
                label="Require post-quantum key exchange (experimental)"
                text="Require post-quantum"
                hint="(experimental)"
                checked={settings.pake === "pq"}
                disabled={sendBusy || receiveBusy}
                onChange={setRequirePostQuantum}
              />
            </div>
          )}

          {offer && (
            <div className="offer" aria-live="polite">
              {offer.kind === "text" && (
                <div className="offer-heading">
                  <span>Incoming text</span>
                  <span>{formatBytes(offer.totalSize)}</span>
                </div>
              )}
              {offer.kind === "files" ? (
                <>
                  <ul className="file-list offer-list">
                    {offer.files.map((file) => (
                      <li key={file.path}>
                        <FileIcon aria-hidden="true" />
                        <span className="file-name">{file.path}</span>
                        <span>{formatBytes(file.size)}</span>
                      </li>
                    ))}
                    {offer.emptyFolders.map((folder) => (
                      <li key={folder}>
                        <span className="folder-glyph" aria-hidden="true">
                          /
                        </span>
                        <span className="file-name">{folder}</span>
                        <span>folder</span>
                      </li>
                    ))}
                  </ul>
                  {storedReceiveActive && storedReceiveExpiresAt && (
                    <p>
                      Encrypted storage expires{" "}
                      {new Date(storedReceiveExpiresAt).toLocaleString()}; this
                      verified download consumes one allowed download.
                    </p>
                  )}
                </>
              ) : (
                <p>
                  Display this encrypted text after it has been received and
                  verified. Nothing will be downloaded.
                </p>
              )}
              <div className="offer-action">
                <button
                  className="primary-button"
                  type="button"
                  onClick={() => void acceptOffer()}
                >
                  {offer.kind === "text" ? (
                    <>
                      <MessageSquareText /> Display text
                    </>
                  ) : (
                    <>
                      <Download /> Download files
                    </>
                  )}
                </button>
              </div>
            </div>
          )}

          {(receiveBusy || (receiveActivity === "done" && receiveProgress)) && !offer ? (
            <ProgressBlock
              progress={receiveProgress}
              status={receiveStatus}
              completed={receiveActivity === "done"}
              startedAtMilliseconds={receiveProgressStartedAt.current}
              sampledAtMilliseconds={receiveProgressSampledAt.current}
            />
          ) : (
            !offer && (
              <StatusMessage
                activity={receiveActivity}
                message={receiveStatus}
              />
            )
          )}
          {receivedText !== undefined && !offer && (
            <section className="received-text" aria-labelledby="received-text-title">
              <div className="received-text-heading">
                <span id="received-text-title">Text received</span>
                <button
                  className={`secondary-button ${receivedTextCopyState}`}
                  type="button"
                  aria-label={
                    receivedTextCopyState === "copied"
                      ? "Text copied"
                      : "Copy text"
                  }
                  onClick={() =>
                    void copyWithFeedback(
                      receivedText,
                      setReceivedTextCopyState,
                      receivedTextCopyReset,
                    )
                  }
                >
                  {receivedTextCopyState === "copied" ? <Check /> : <Copy />}
                  {receivedTextCopyState === "copied" ? "Copied" : "Copy text"}
                </button>
              </div>
              <pre aria-label="Received text" tabIndex={0}>{receivedText}</pre>
              <span className="visually-hidden" role="status" aria-live="polite">
                {receivedTextCopyState === "copied"
                  ? "Text copied"
                  : receivedTextCopyState === "error"
                    ? "Copy failed"
                    : ""}
              </span>
            </section>
          )}
          {completedReceive.length > 0 && !receivingText && (
            <ul className="completed-files">
              {completedReceive.map((name) => (
                <li key={name}>
                  <Check /> {name}
                </li>
              ))}
            </ul>
          )}

          {!offer &&
            (receiveBusy ? (
              <button
                className="primary-button inverted"
                type="button"
                onClick={(event) => {
                  // This DOM button becomes the submit button when cancelled.
                  event.preventDefault();
                  receiveAbort.current?.abort();
                  setOffer(undefined);
                  setReceiveActivity("idle");
                  setReceiveStatus("Transfer cancelled");
                }}
              >
                <X /> Cancel receive
              </button>
            ) : (
              <button
                className="primary-button"
                type="submit"
                disabled={receiveCode.trim().length < 6}
              >
                <Download /> Receive
              </button>
            ))}
        </form>
        )}
        </section>
      )}

      {!receiveOnly && task === "ssh" && (
        <Suspense
          fallback={
            <section className="ssh-workspace" aria-live="polite">
              <article className="panel ssh-loading">
                Loading secure terminal…
              </article>
            </section>
          }
        >
          <SSHPanel
            key={sshInvitation}
            initialCode={sshInvitation}
            settings={settings}
            theme={theme}
            onActiveChange={setSSHActive}
          />
        </Suspense>
      )}

      <dialog
        ref={relaySettingsDialog}
        id="relay-settings"
        className="relay-settings-modal"
        aria-labelledby="relay-settings-title"
        onClick={(event) => {
          if (event.target === event.currentTarget) event.currentTarget.close();
        }}
      >
        <div className="relay-settings-content">
          <header className="relay-settings-header">
            <h2 id="relay-settings-title">Relay settings</h2>
            <button
              className="relay-settings-close"
              type="button"
              aria-label="Close relay settings"
              onClick={() => relaySettingsDialog.current?.close()}
            >
              <X aria-hidden="true" />
            </button>
          </header>
          <form
            className="settings-grid"
            autoComplete="off"
            onSubmit={(event) => event.preventDefault()}
          >
            <label>
              <span>WebSocket gateway</span>
              <input
                value={settings.gatewayURL}
                disabled={sendBusy || receiveBusy || sshActive}
                spellCheck={false}
                onChange={(event) =>
                  setSettings((current) => ({
                    ...current,
                    gatewayURL: event.target.value,
                  }))
                }
              />
            </label>
            <label>
              <span>CLI relay addresses</span>
              <input
                value={settings.relayAddresses.join(", ")}
                readOnly
                spellCheck={false}
              />
            </label>
            <label>
              <span>Relay password</span>
              <input
                type="password"
                name="relay-password"
                autoComplete="off"
                value={settings.relayPassword}
                disabled={sendBusy || receiveBusy || sshActive}
                onChange={(event) =>
                  setSettings((current) => ({
                    ...current,
                    relayPassword: event.target.value,
                  }))
                }
              />
            </label>
            <label className="checkbox-label">
              <input
                type="checkbox"
                checked={rememberPassword}
                onChange={(event) => setRememberPassword(event.target.checked)}
              />
              <span>Remember relay password on this device</span>
            </label>
          </form>
        </div>
      </dialog>

      {embedded && (
        <nav className="docs-header-actions" aria-label="Docs navigation">
          <a href="/blog" aria-label="croc docs home">croc docs</a>
          {task !== "home" && (
            <button
              type="button"
              disabled={navigationLocked}
              onClick={() => navigateTask("home")}
            >
              <X aria-hidden="true" /> Hide controls
            </button>
          )}
          <button
            type="button"
            aria-haspopup="dialog"
            aria-controls="relay-settings"
            onClick={() => relaySettingsDialog.current?.showModal()}
          >
            Relay settings
          </button>
          <button
            className="docs-theme-toggle"
            type="button"
            aria-label={`Switch to ${theme === "dark" ? "light" : "dark"} mode`}
            onClick={() => setTheme((current) => current === "dark" ? "light" : "dark")}
          >
            {theme === "dark" ? "Light mode" : "Dark mode"}
          </button>
        </nav>
      )}

      {!embedded && <>
      <div className="home-resources">
        <CliDownload />
        <BlogTeaser />
      </div>

      {!receiveOnly && <HomeReviews />}

      <footer className="site-footer">
        <div className="site-footer-links">
          <span>
            made by{" "}
            <a
              href="https://github.com/sponsors/schollz"
              target="_blank"
              rel="noopener noreferrer"
            >
              schollz
            </a>
          </span>
          <span aria-hidden="true">·</span>
          <a
            href={crocRepository}
            target="_blank"
            rel="noopener noreferrer"
          >
            github
          </a>
          <span aria-hidden="true">·</span>
          <button
            className="footer-relay-link"
            type="button"
            aria-haspopup="dialog"
            aria-controls="relay-settings"
            onClick={() => relaySettingsDialog.current?.showModal()}
          >
            relay
          </button>
          <span aria-hidden="true">·</span>
          <button
            className="footer-theme-toggle"
            type="button"
            aria-label={`Switch to ${theme === "dark" ? "light" : "dark"} mode`}
            onClick={() =>
              setTheme((current) => (current === "dark" ? "light" : "dark"))
            }
          >
            {theme === "dark" ? "light mode" : "dark mode"}
          </button>
          <span aria-hidden="true">·</span>
          <span>
            hosted with{" "}
            <a
              href="https://disco.cloud"
              target="_blank"
              rel="noopener noreferrer"
            >
              disco
            </a>
          </span>
        </div>

        <details className="tools-menu">
          <summary>other tools</summary>
          <ul>
            {otherTools.map((tool) => (
              <li key={tool.href}>
                <a
                  href={tool.href}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <strong>{tool.name}</strong>
                  <span>{tool.description}</span>
                </a>
              </li>
            ))}
          </ul>
        </details>
      </footer>
      </>}
      </Shell>
    </>
  );
}
