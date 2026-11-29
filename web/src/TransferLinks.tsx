import {
  BookOpenText,
  Download,
  Terminal,
  Upload,
} from "lucide-react";
import { FaGithub } from "react-icons/fa";

const akesiWebsite = "https://github.com/homura-ai/akesi#readme";
const akesiRepository = "https://github.com/homura-ai/akesi";

export function TransferLinks() {
  return (
    <nav className="transfer-links" aria-label="More ways to transfer with akesi">
      <a href="/#send-panel">
        <Upload aria-hidden="true" />
        <span><strong>Send in your browser</strong><small>No install needed</small></span>
      </a>
      <a href="/#receive">
        <Download aria-hidden="true" />
        <span><strong>Receive in your browser</strong><small>Paste a code or link</small></span>
      </a>
      <a href="/#cli-download">
        <Terminal aria-hidden="true" />
        <span><strong>Download the akesi CLI</strong><small>Windows, macOS, and Linux</small></span>
      </a>
      <a href={akesiWebsite} target="_blank" rel="noopener noreferrer">
        <BookOpenText aria-hidden="true" />
        <span><strong>Read the akesi guide</strong><small>Install and usage docs</small></span>
      </a>
      <a href={akesiRepository} target="_blank" rel="noopener noreferrer">
        <FaGithub aria-hidden="true" />
        <span><strong>Explore the codebase</strong><small>Source, issues, and releases</small></span>
      </a>
    </nav>
  );
}
