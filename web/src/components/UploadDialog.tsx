import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react';
import { X } from 'lucide-react';

import {
  describeError,
  isDuplicateDocument,
  isUnauthorized,
  uploadDocument,
} from '../api/client';
import type {
  DocumentRow,
  IngestEvent,
  Principal,
} from '../types';
import { Badge } from './ui/badge';
import { Button } from './ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/dialog';
import { Input } from './ui/input';
import { Label } from './ui/label';
import { Switch } from './ui/switch';

interface UploadDialogProps {
  apiKey: string;
  principal: Principal;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onUnauthorized: () => void;
  onUploaded: (document: DocumentRow) => void;
  onDuplicate: (document: DocumentRow) => void;
  eventsByDocument: Record<string, IngestEvent[]>;
}

type NameField = 'principals' | 'groups';

function numberDetail(event: IngestEvent, key: string): number | undefined {
  const value = event.detail?.[key];
  return typeof value === 'number' ? value : undefined;
}

function stringDetail(event: IngestEvent, key: string): string | undefined {
  const value = event.detail?.[key];
  return typeof value === 'string' ? value : undefined;
}

function namesWithDraft(names: string[], draft: string): string[] {
  const name = draft.trim();
  if (!name || names.includes(name)) return names;
  return [...names, name];
}

interface NameChipsProps {
  id: string;
  label: string;
  names: string[];
  draft: string;
  placeholder: string;
  onDraftChange: (value: string) => void;
  onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => void;
  onRemove: (name: string) => void;
}

function NameChips({
  id,
  label,
  names,
  draft,
  placeholder,
  onDraftChange,
  onKeyDown,
  onRemove,
}: NameChipsProps) {
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{label}</Label>
      {names.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {names.map((name) => (
            <span
              className="inline-flex items-center gap-1 rounded-md border bg-muted px-2 py-0.5 text-xs"
              key={name}
            >
              {name}
              <button
                type="button"
                aria-label={`Remove ${name}`}
                className="rounded-xs text-muted-foreground hover:text-foreground"
                onClick={() => onRemove(name)}
              >
                <X className="size-3" />
              </button>
            </span>
          ))}
        </div>
      )}
      <Input
        id={id}
        value={draft}
        placeholder={placeholder}
        onChange={(event) => onDraftChange(event.target.value)}
        onKeyDown={onKeyDown}
      />
    </div>
  );
}

/** ingestStepLabel is one line of the live ingest progress. */
export function ingestStepLabel(event: IngestEvent): string | null {
  switch (event.type) {
    case 'parse_started':
      return `Parsing (attempt ${numberDetail(event, 'attempt') ?? 1})`;
    case 'parse_finished':
      return `Parsed into ${numberDetail(event, 'chunks') ?? 0} Chunks`;
    case 'embed_batch_finished':
      return `Embedded Chunks ${numberDetail(event, 'from') ?? 0}–${numberDetail(event, 'to') ?? 0}`;
    case 'upload_replaced':
      return 'Source File replaced';
    case 'completed':
      return 'Completed';
    case 'failed':
      return `Failed: ${stringDetail(event, 'reason') ?? 'Ingest failed'}`;
    default:
      return null;
  }
}

/**
 * UploadDialog uploads one Source File with its Access List, then shows the
 * new Document's Ingest Events as they arrive.
 */
export function UploadDialog({
  apiKey,
  principal,
  open,
  onOpenChange,
  onUnauthorized,
  onUploaded,
  onDuplicate,
  eventsByDocument,
}: UploadDialogProps) {
  const [file, setFile] = useState<File | null>(null);
  const [principals, setPrincipals] = useState<string[]>([]);
  const [groups, setGroups] = useState<string[]>([]);
  const [principalDraft, setPrincipalDraft] = useState('');
  const [groupDraft, setGroupDraft] = useState('');
  const [everyone, setEveryone] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [error, setError] = useState('');
  const [duplicate, setDuplicate] = useState<DocumentRow | null>(null);
  const [uploaded, setUploaded] = useState<DocumentRow | null>(null);
  const [session, setSession] = useState(0);
  const attemptRef = useRef(0);

  useEffect(() => {
    if (open) return;
    attemptRef.current += 1;
    setFile(null);
    setPrincipals([]);
    setGroups([]);
    setPrincipalDraft('');
    setGroupDraft('');
    setEveryone(false);
    setUploading(false);
    setError('');
    setDuplicate(null);
    setUploaded(null);
    setSession((current) => current + 1);
  }, [open]);

  function addName(field: NameField, raw: string) {
    const name = raw.trim();
    if (!name) return;
    if (field === 'principals') {
      setPrincipals((current) => (current.includes(name) ? current : [...current, name]));
      setPrincipalDraft('');
    } else {
      setGroups((current) => (current.includes(name) ? current : [...current, name]));
      setGroupDraft('');
    }
  }

  function removeName(field: NameField, name: string) {
    if (field === 'principals') {
      setPrincipals((current) => current.filter((known) => known !== name));
    } else {
      setGroups((current) => current.filter((known) => known !== name));
    }
  }

  function handleNameKeyDown(event: KeyboardEvent<HTMLInputElement>, field: NameField) {
    if (event.key !== 'Enter' && event.key !== ',') return;
    event.preventDefault();
    addName(field, event.currentTarget.value);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!file || uploading) return;

    const attempt = attemptRef.current;
    const sentPrincipals = namesWithDraft(principals, principalDraft);
    const sentGroups = namesWithDraft(groups, groupDraft);
    setPrincipals(sentPrincipals);
    setGroups(sentGroups);
    setPrincipalDraft('');
    setGroupDraft('');
    setUploading(true);
    setError('');
    setDuplicate(null);
    try {
      const document = await uploadDocument(apiKey, file, {
        principals: sentPrincipals,
        groups: sentGroups,
        everyone,
      });
      onUploaded(document);
      if (attempt !== attemptRef.current) return;
      setUploaded(document);
    } catch (err) {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return;
      }
      if (attempt !== attemptRef.current) return;
      if (isDuplicateDocument(err)) {
        setDuplicate(err.document);
        return;
      }
      setError(describeError(err));
    } finally {
      if (attempt === attemptRef.current) setUploading(false);
    }
  }

  const steps = uploaded ? (eventsByDocument[uploaded.id] ?? []) : [];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Upload a Document</DialogTitle>
          <DialogDescription>
            Upload one Source File and choose who can read it. You can always
            read it.
          </DialogDescription>
        </DialogHeader>

        {uploaded ? (
          <div className="space-y-3">
            <p className="text-sm font-medium break-words">{uploaded.title}</p>
            <Badge variant="outline">Ingest</Badge>
            {steps.length === 0 ? (
              <p className="text-sm text-muted-foreground">Waiting for ingest to start…</p>
            ) : (
              <ul aria-label="Ingest steps" className="space-y-1 text-sm">
                {steps.map((step, index) => {
                  const label = ingestStepLabel(step);
                  return label ? (
                    <li className="flex gap-2" key={`${step.type}-${index}`}>
                      <span aria-hidden="true" className="text-muted-foreground">
                        {index + 1}.
                      </span>
                      <span
                        className={
                          step.type === 'failed' ? 'text-destructive' : undefined
                        }
                      >
                        {label}
                      </span>
                    </li>
                  ) : null;
                })}
              </ul>
            )}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
                Done
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <form className="space-y-4" onSubmit={submit}>
            <div className="space-y-2">
              <Label htmlFor="upload-file">Source File</Label>
              <Input
                key={session}
                id="upload-file"
                type="file"
                onChange={(event) => setFile(event.target.files?.[0] ?? null)}
              />
            </div>

            <NameChips
              id="upload-principals"
              label="Principals"
              names={principals}
              draft={principalDraft}
              placeholder="Add a Principal"
              onDraftChange={setPrincipalDraft}
              onKeyDown={(event) => handleNameKeyDown(event, 'principals')}
              onRemove={(name) => removeName('principals', name)}
            />

            <div className="space-y-2">
              <NameChips
                id="upload-groups"
                label="Groups"
                names={groups}
                draft={groupDraft}
                placeholder="Add a Group"
                onDraftChange={setGroupDraft}
                onKeyDown={(event) => handleNameKeyDown(event, 'groups')}
                onRemove={(name) => removeName('groups', name)}
              />
              {principal.groups.length > 0 && (
                <div className="flex flex-wrap gap-1">
                  {principal.groups.map((group) => (
                    <Button
                      key={group.id}
                      type="button"
                      variant="outline"
                      size="xs"
                      onClick={() => addName('groups', group.name)}
                    >
                      {group.name}
                    </Button>
                  ))}
                </div>
              )}
            </div>

            <div className="flex items-start gap-2">
              <Switch
                id="upload-everyone"
                checked={everyone}
                onCheckedChange={setEveryone}
              />
              <div className="space-y-1">
                <Label htmlFor="upload-everyone">Everyone</Label>
                <p className="text-xs text-muted-foreground">
                  Every Principal, including ones created later, can read it.
                </p>
              </div>
            </div>

            {error && (
              <p role="alert" className="text-sm text-destructive">
                {error}
              </p>
            )}
            {duplicate && (
              <p role="alert" className="text-sm text-destructive">
                You already uploaded this Source File as{' '}
                <Button
                  type="button"
                  variant="link"
                  className="h-auto p-0 text-sm underline underline-offset-4"
                  onClick={() => onDuplicate(duplicate)}
                >
                  {duplicate.title}
                </Button>
                .
              </p>
            )}

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
              >
                Cancel
              </Button>
              <Button type="submit" disabled={!file || uploading}>
                {uploading ? 'Uploading…' : 'Upload'}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
