import {RotateCcw, Save} from 'lucide-react';
import type {ReactNode} from 'react';
export function Group({
  title,
  note,
  dirty,
  disabled,
  onSave,
  onReset,
  children,
  label,
  invalid,
}: {
  title: string;
  note: string;
  dirty: boolean;
  disabled: boolean;
  onSave: () => void;
  onReset: () => void;
  children: ReactNode;
  label?: string;
  invalid?: boolean;
}) {
  return (
    <form
      className="cfg-group"
      onSubmit={(e) => {
        e.preventDefault();
        if (dirty && !disabled && !invalid) onSave();
      }}
    >
      <header>
        <div>
          <h3>{title}</h3>
          <p>{note}</p>
        </div>
        {dirty && (
          <button type="button" disabled={disabled} aria-label={`撤销${title}`} onClick={onReset}>
            <RotateCcw size={14} />
            撤销
          </button>
        )}
        <button
          className={dirty ? 'primary' : ''}
          disabled={!dirty || disabled || invalid}
          aria-label={label ?? `保存${title}`}
        >
          <Save size={14} />
          保存
        </button>
      </header>
      <fieldset disabled={disabled}>{children}</fieldset>
    </form>
  );
}
