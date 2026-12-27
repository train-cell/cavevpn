import { useId, type InputHTMLAttributes, type ReactElement, type ReactNode, type Ref, type SelectHTMLAttributes, type TextareaHTMLAttributes } from "react";
import { ChevronDown, CircleAlert } from "lucide-react";
import { cx } from "../cx";

interface FieldProps {
  label: ReactNode;
  hint?: ReactNode;
  error?: string | null;
  className?: string;
}

interface Wiring {
  id: string;
  "aria-describedby": string | undefined;
  "aria-invalid": true | undefined;
}

export function Field({ label, hint, error, className, children }: FieldProps & { children: (wiring: Wiring) => ReactNode }): ReactElement {
  const id = useId();
  const described = [error && `${id}-error`, hint && `${id}-hint`].filter(Boolean).join(" ");
  return (
    <div className={cx("cv-field", className)}>
      <label className="cv-field__label" htmlFor={id}>
        {label}
      </label>
      {children({ id, "aria-describedby": described || undefined, "aria-invalid": error ? true : undefined })}
      {error ? (
        <p className="cv-field__error" id={`${id}-error`}>
          <CircleAlert size={14} aria-hidden="true" />
          {error}
        </p>
      ) : null}
      {hint ? (
        <p className="cv-field__hint" id={`${id}-hint`}>
          {hint}
        </p>
      ) : null}
    </div>
  );
}

type Without<T> = Omit<T, "id" | "aria-describedby" | "aria-invalid">;

export function TextField({ label, hint, error, className, ref, ...rest }: FieldProps & Without<InputHTMLAttributes<HTMLInputElement>> & { ref?: Ref<HTMLInputElement> }): ReactElement {
  return (
    <Field label={label} hint={hint} error={error ?? null} {...(className ? { className } : {})}>
      {(wiring) => <input ref={ref} className="cv-input" autoComplete="off" spellCheck={false} {...rest} {...wiring} />}
    </Field>
  );
}

export function TextArea({ label, hint, error, className, ...rest }: FieldProps & Without<TextareaHTMLAttributes<HTMLTextAreaElement>>): ReactElement {
  return (
    <Field label={label} hint={hint} error={error ?? null} {...(className ? { className } : {})}>
      {(wiring) => <textarea className="cv-input cv-input--area" autoComplete="off" spellCheck={false} {...rest} {...wiring} />}
    </Field>
  );
}

export function SelectField({ label, hint, error, className, children, ref, ...rest }: FieldProps & Without<SelectHTMLAttributes<HTMLSelectElement>> & { ref?: Ref<HTMLSelectElement> }): ReactElement {
  return (
    <Field label={label} hint={hint} error={error ?? null} {...(className ? { className } : {})}>
      {(wiring) => (
        <span className="cv-select">
          <select ref={ref} className="cv-input" {...rest} {...wiring}>
            {children}
          </select>
          <ChevronDown size={16} aria-hidden="true" />
        </span>
      )}
    </Field>
  );
}

interface SwitchProps {
  label: ReactNode;
  hint?: ReactNode;
  checked: boolean;
  disabled?: boolean;
  pending?: boolean;
  onChange: (checked: boolean) => void;
}

export function Switch({ label, hint, checked, disabled, pending, onChange }: SwitchProps): ReactElement {
  const id = useId();
  return (
    <div className="cv-switch">
      <span className="cv-switch__text">
        <label id={`${id}-label`} htmlFor={id}>
          {label}
        </label>
        {hint ? (
          <span className="cv-field__hint" id={`${id}-hint`}>
            {hint}
          </span>
        ) : null}
      </span>
      <button
        id={id}
        type="button"
        role="switch"
        aria-checked={checked}
        aria-labelledby={`${id}-label`}
        aria-describedby={hint ? `${id}-hint` : undefined}
        aria-busy={pending || undefined}
        aria-disabled={pending || undefined}
        disabled={disabled}
        className="cv-switch__track"
        onClick={() => {
          if (!pending) onChange(!checked);
        }}
      >
        <span className="cv-switch__thumb" />
      </button>
    </div>
  );
}

export function Checkbox({ label, hint, checked, disabled, onChange }: Omit<SwitchProps, "pending">): ReactElement {
  const id = useId();
  return (
    <div className="cv-check">
      <input id={id} type="checkbox" checked={checked} disabled={disabled} aria-describedby={hint ? `${id}-hint` : undefined} onChange={(event) => onChange(event.target.checked)} />
      <span>
        <label htmlFor={id}>{label}</label>
        {hint ? (
          <span className="cv-field__hint" id={`${id}-hint`}>
            {hint}
          </span>
        ) : null}
      </span>
    </div>
  );
}

export interface Choice<T extends string> {
  value: T;
  label: string;
  /** Shown under the label of a card. */
  detail?: ReactNode;
  icon?: ReactNode;
  disabled?: boolean;
}

interface ChoiceProps<T extends string> {
  label: string;
  name: string;
  value: T | null;
  choices: readonly Choice<T>[];
  onChange: (value: T) => void;
  className?: string;
}

/** A small set of options in one line. Arrow keys move and choose, as in any radio group. */
export function Segmented<T extends string>({ label, name, value, choices, onChange, className }: ChoiceProps<T>): ReactElement {
  return (
    <fieldset className={cx("cv-segmented", className)}>
      <legend className="cv-hidden">{label}</legend>
      {choices.map((choice) => (
        <label key={choice.value} className="cv-segmented__item">
          <input type="radio" name={name} value={choice.value} checked={choice.value === value} disabled={choice.disabled} onChange={() => onChange(choice.value)} />
          <span>
            {choice.icon}
            {choice.label}
          </span>
        </label>
      ))}
    </fieldset>
  );
}

/** Options that need an explanation, one under the other. */
export function ChoiceCards<T extends string>({ label, name, value, choices, onChange, className }: ChoiceProps<T>): ReactElement {
  return (
    <fieldset className={cx("cv-cards", className)}>
      <legend className="cv-hidden">{label}</legend>
      {choices.map((choice) => (
        <label key={choice.value} className="cv-cards__item">
          <input type="radio" name={name} value={choice.value} checked={choice.value === value} disabled={choice.disabled} onChange={() => onChange(choice.value)} />
          {choice.icon ? <span className="cv-cards__icon">{choice.icon}</span> : null}
          <span className="cv-cards__text">
            <strong>{choice.label}</strong>
            {choice.detail ? <span>{choice.detail}</span> : null}
          </span>
          <span className="cv-cards__dot" aria-hidden="true" />
        </label>
      ))}
    </fieldset>
  );
}
