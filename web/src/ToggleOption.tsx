type ToggleOptionProps = {
  label: string;
  text?: string;
  hint?: string;
  description?: string;
  checked: boolean;
  disabled?: boolean;
  onChange(checked: boolean): void;
};

export function ToggleOption({ label, text = label, hint, description, checked, disabled, onChange }: ToggleOptionProps) {
  return (
    <label className="option-toggle" title={description}>
      <input
        type="checkbox"
        aria-label={label}
        aria-description={description}
        checked={checked}
        disabled={disabled}
        onChange={(event) => onChange(event.target.checked)}
      />
      <span className="option-toggle-track" aria-hidden="true">
        <span className="option-toggle-thumb" />
      </span>
      <span className="option-toggle-label">
        {text}{hint && <small>{hint}</small>}
      </span>
    </label>
  );
}
