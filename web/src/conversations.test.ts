import { describe, expect, it, vi } from 'vitest';

import {
  conversationTitle,
  listConversations,
  rememberConversation,
  removeConversation,
} from './conversations';

const stored = (id: string, title: string, updatedAt: string) => ({
  id,
  title,
  updated_at: updatedAt,
});

describe('conversations storage', () => {
  it('keeps one list per Principal', () => {
    rememberConversation('principal-1', 'conversation-1', 'First?', '2026-01-01T00:00:00Z');
    rememberConversation('principal-2', 'conversation-2', 'Other?', '2026-01-02T00:00:00Z');

    expect(listConversations('principal-1')).toEqual([
      stored('conversation-1', 'First?', '2026-01-01T00:00:00Z'),
    ]);
    expect(listConversations('principal-2')).toEqual([
      stored('conversation-2', 'Other?', '2026-01-02T00:00:00Z'),
    ]);
    expect(JSON.parse(localStorage.getItem('trelis.conversations.principal-1') ?? '[]')).toEqual([
      stored('conversation-1', 'First?', '2026-01-01T00:00:00Z'),
    ]);
  });

  it('lists the newest Conversation first', () => {
    rememberConversation('principal-1', 'conversation-1', 'One', '2026-01-01T00:00:00Z');
    rememberConversation('principal-1', 'conversation-2', 'Two', '2026-01-02T00:00:00Z');

    expect(listConversations('principal-1')).toEqual([
      stored('conversation-2', 'Two', '2026-01-02T00:00:00Z'),
      stored('conversation-1', 'One', '2026-01-01T00:00:00Z'),
    ]);
  });

  it('moves a Conversation back to the top without changing its first title', () => {
    rememberConversation('principal-1', 'conversation-1', 'What is the rate?', '2026-01-01T00:00:00Z');
    rememberConversation('principal-1', 'conversation-2', 'Another question', '2026-01-02T00:00:00Z');
    rememberConversation('principal-1', 'conversation-1', 'And in 2024?', '2026-01-03T00:00:00Z');

    expect(listConversations('principal-1')).toEqual([
      stored('conversation-1', 'What is the rate?', '2026-01-03T00:00:00Z'),
      stored('conversation-2', 'Another question', '2026-01-02T00:00:00Z'),
    ]);
  });

  it('keeps at most twenty Conversations and drops the oldest', () => {
    for (let index = 0; index < 21; index += 1) {
      rememberConversation(
        'principal-1',
        `conversation-${index}`,
        `Question ${index}`,
        `2026-01-${String(index + 1).padStart(2, '0')}T00:00:00Z`,
      );
    }

    const list = listConversations('principal-1');
    expect(list).toHaveLength(20);
    expect(list[0].id).toBe('conversation-20');
    expect(list.some((conversation) => conversation.id === 'conversation-0')).toBe(false);
  });

  it('removes one Conversation and leaves the rest', () => {
    rememberConversation('principal-1', 'conversation-1', 'One', '2026-01-01T00:00:00Z');
    rememberConversation('principal-1', 'conversation-2', 'Two', '2026-01-02T00:00:00Z');

    expect(removeConversation('principal-1', 'conversation-1')).toEqual([
      stored('conversation-2', 'Two', '2026-01-02T00:00:00Z'),
    ]);
    expect(listConversations('principal-1')).toEqual([
      stored('conversation-2', 'Two', '2026-01-02T00:00:00Z'),
    ]);
  });

  it('treats malformed stored JSON as an empty list', () => {
    localStorage.setItem('trelis.conversations.principal-1', 'not json');

    expect(listConversations('principal-1')).toEqual([]);
  });

  it('drops stored entries that are not a Conversation', () => {
    localStorage.setItem(
      'trelis.conversations.principal-1',
      JSON.stringify([
        { id: 'conversation-1' },
        stored('conversation-2', 'Two', '2026-01-02T00:00:00Z'),
        { id: 'conversation-3', title: 'Three', updated_at: 3 },
      ]),
    );

    expect(listConversations('principal-1')).toEqual([
      stored('conversation-2', 'Two', '2026-01-02T00:00:00Z'),
    ]);
  });

  it('keeps the first entry when the same Conversation is stored twice', () => {
    localStorage.setItem(
      'trelis.conversations.principal-1',
      JSON.stringify([
        stored('conversation-1', 'First title', '2026-01-01T00:00:00Z'),
        stored('conversation-1', 'Second title', '2026-01-02T00:00:00Z'),
        stored('conversation-2', 'Two', '2026-01-03T00:00:00Z'),
      ]),
    );

    expect(listConversations('principal-1')).toEqual([
      stored('conversation-1', 'First title', '2026-01-01T00:00:00Z'),
      stored('conversation-2', 'Two', '2026-01-03T00:00:00Z'),
    ]);
  });

  it('returns an empty list and still remembers when storage throws', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('storage is unavailable');
    });
    expect(listConversations('principal-1')).toEqual([]);

    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('storage is unavailable');
    });
    expect(() =>
      rememberConversation('principal-1', 'conversation-1', 'One', '2026-01-01T00:00:00Z'),
    ).not.toThrow();
    expect(
      rememberConversation('principal-1', 'conversation-1', 'One', '2026-01-01T00:00:00Z'),
    ).toEqual([stored('conversation-1', 'One', '2026-01-01T00:00:00Z')]);
  });
});

describe('conversationTitle', () => {
  it('collapses whitespace into one line', () => {
    expect(conversationTitle('  What   is\nthis?  ')).toBe('What is this?');
  });

  it('cuts a long question to eighty characters with an ellipsis', () => {
    const title = conversationTitle('x'.repeat(100));

    expect(title).toHaveLength(80);
    expect(title.endsWith('…')).toBe(true);
  });
});
