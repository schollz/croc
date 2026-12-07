import { Fragment } from "react";

type SendContentTabsProps = {
  value: "files" | "text";
  disabled?: boolean;
  onChange(value: "files" | "text"): void;
};

export function SendContentTabs({ value, disabled, onChange }: SendContentTabsProps) {
  return (
    <h2 className="send-content-heading">
      <span className="send-content-tabs" role="tablist" aria-label="Send content">
        {(["files", "text"] as const).map((content) => (
          <Fragment key={content}>
            {content === "text" && <span className="send-content-separator" aria-hidden="true">/</span>}
            <button
              id={`send-content-${content}-tab`}
              type="button"
              role="tab"
              aria-selected={value === content}
              aria-controls={disabled ? undefined : "send-content-panel"}
              tabIndex={value === content ? 0 : -1}
              disabled={disabled}
              onClick={() => onChange(content)}
              onKeyDown={(event) => {
                let next: "files" | "text";
                if (event.key === "Home") next = "files";
                else if (event.key === "End") next = "text";
                else if (event.key === "ArrowLeft" || event.key === "ArrowRight") next = content === "files" ? "text" : "files";
                else return;
                event.preventDefault();
                onChange(next);
                event.currentTarget.parentElement?.querySelector<HTMLButtonElement>(`#send-content-${next}-tab`)?.focus();
              }}
            >
              Send {content}
            </button>
          </Fragment>
        ))}
      </span>
    </h2>
  );
}
