// The recent Conversation list is per browser and per Principal, so another
// Principal on the same browser sees only their own.
const KEY_PREFIX = 'trelis.conversations.';
const MAX_CONVERSATIONS = 20;
const TITLE_MAX_LENGTH = 80;

/** CONVERSATION_GONE_NOTICE says the open Conversation no longer exists. */
export const CONVERSATION_GONE_NOTICE =
  'That conversation is no longer available. Ask again to start a new one.';

/** StoredConversation is one recent Conversation kept in browser storage. */
export interface StoredConversation {
  id: string;
  title: string;
  updated_at: string;
}

function storageKey(principalId: string): string {
  return `${KEY_PREFIX}${principalId}`;
}

function isStoredConversation(value: unknown): value is StoredConversation {
  if (typeof value !== 'object' || value === null) return false;
  const record = value as Record<string, unknown>;
  return (
    typeof record.id === 'string' &&
    typeof record.title === 'string' &&
    typeof record.updated_at === 'string'
  );
}

/** Returns the Principal's recent Conversations, newest first. */
export function listConversations(principalId: string): StoredConversation[] {
  try {
    const raw = localStorage.getItem(storageKey(principalId));
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];

    const conversations: StoredConversation[] = [];
    const seen = new Set<string>();
    for (const value of parsed) {
      if (!isStoredConversation(value) || seen.has(value.id)) continue;
      seen.add(value.id);
      conversations.push(value);
      if (conversations.length === MAX_CONVERSATIONS) break;
    }
    return conversations;
  } catch {
    return [];
  }
}

function write(principalId: string, conversations: StoredConversation[]): void {
  try {
    localStorage.setItem(storageKey(principalId), JSON.stringify(conversations));
  } catch {
    // Storage may be unavailable; the list still works until the page reloads.
  }
}

/** Cuts a question down to a one-line title for the sidebar. */
export function conversationTitle(question: string): string {
  const text = question.trim().replace(/\s+/g, ' ');
  const characters = Array.from(text);
  if (characters.length <= TITLE_MAX_LENGTH) return text;
  return `${characters.slice(0, TITLE_MAX_LENGTH - 1).join('')}…`;
}

/**
 * Records a Conversation as the Principal's most recent one. Its title stays
 * the first question it was given; a later question only moves it to the top.
 */
export function rememberConversation(
  principalId: string,
  id: string,
  question: string,
  updatedAt: string,
): StoredConversation[] {
  const current = listConversations(principalId);
  const existing = current.find((conversation) => conversation.id === id);
  const next = [
    {
      id,
      title: existing?.title ?? conversationTitle(question),
      updated_at: updatedAt,
    },
    ...current.filter((conversation) => conversation.id !== id),
  ].slice(0, MAX_CONVERSATIONS);
  write(principalId, next);
  return next;
}

/** Removes one Conversation from the Principal's recent list. */
export function removeConversation(
  principalId: string,
  id: string,
): StoredConversation[] {
  const next = listConversations(principalId).filter(
    (conversation) => conversation.id !== id,
  );
  write(principalId, next);
  return next;
}
