import { useEffect, useState } from 'react';

import { Button } from './ui/button';
import { Input } from './ui/input';
import { Label } from './ui/label';

interface SecretFieldProps {
  id: string;
  label: string;
  /** setText is shown when a stored value exists, e.g. "Secret set". */
  setText: string;
  value: string;
  onChange: (value: string) => void;
  /** stored reports whether the server holds a value the operator cannot see. */
  stored: boolean;
  /** needsReentry requires a new value because the URL changed. */
  needsReentry: boolean;
  reentryNote: string;
  /** testHint explains that testing needs the value entered again. */
  testHint?: string;
}

/**
 * SecretField writes one write-only secret: a stored value shows only as set,
 * with Replace revealing an empty input.
 */
export function SecretField({
  id,
  label,
  setText,
  value,
  onChange,
  stored,
  needsReentry,
  reentryNote,
  testHint,
}: SecretFieldProps) {
  const [revealed, setRevealed] = useState(false);

  useEffect(() => {
    setRevealed(false);
  }, [stored, needsReentry]);

  if (stored && !needsReentry && !revealed) {
    return (
      <div className="space-y-2">
        <div className="flex items-center gap-2">
          <p className="text-sm">{setText}</p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setRevealed(true)}
          >
            Replace
          </Button>
        </div>
        {value === '' && testHint && (
          <p className="text-xs text-muted-foreground">{testHint}</p>
        )}
      </div>
    );
  }

  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        type="password"
        autoComplete="off"
        value={value}
        onChange={(event) => onChange(event.target.value)}
      />
      {needsReentry && (
        <p className="text-xs text-destructive">{reentryNote}</p>
      )}
      {stored && !needsReentry && value === '' && testHint && (
        <p className="text-xs text-muted-foreground">{testHint}</p>
      )}
    </div>
  );
}
