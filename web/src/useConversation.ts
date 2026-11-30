import { useCallback, useEffect, useRef, useState } from 'react';

import { createConversation, getConversation } from './api/client';
import {
  listConversations,
  rememberConversation,
  removeConversation,
  type StoredConversation,
} from './conversations';
import type { Conversation } from './types';

/** UseConversationResult is the open Conversation and the Principal's recent list. */
export interface UseConversationResult {
  conversationId: string | null;
  conversations: StoredConversation[];
  ensureConversation: (question: string) => Promise<string | null>;
  /** openConversation reads a Conversation unless isCurrent says the pick was overtaken. */
  openConversation: (
    id: string,
    isCurrent?: () => boolean,
  ) => Promise<Conversation | null>;
  forgetConversation: (id: string) => boolean;
  startNewConversation: () => void;
}

/**
 * useConversation creates a Conversation on the first question, keeps the
 * Principal's recent list in browser storage, and switches between them. A
 * create or reopen a later action has overtaken is ignored.
 */
export function useConversation(
  apiKey: string,
  principalId: string,
): UseConversationResult {
  const [conversationId, setConversationId] = useState<string | null>(null);
  const [conversations, setConversations] = useState<StoredConversation[]>(() =>
    listConversations(principalId),
  );
  const conversationIdRef = useRef<string | null>(null);
  const request = useRef(0);

  useEffect(() => {
    setConversations(listConversations(principalId));
  }, [principalId]);

  const remember = useCallback(
    (id: string, question: string) =>
      setConversations(
        rememberConversation(principalId, id, question, new Date().toISOString()),
      ),
    [principalId],
  );

  const ensureConversation = useCallback(
    async (question: string) => {
      const token = ++request.current;
      const current = conversationIdRef.current;
      if (current) {
        remember(current, question);
        return current;
      }

      try {
        const created = await createConversation(apiKey);
        if (request.current !== token) return null;
        remember(created.id, question);
        conversationIdRef.current = created.id;
        setConversationId(created.id);
        return created.id;
      } catch (err) {
        if (request.current !== token) return null;
        throw err;
      }
    },
    [apiKey, remember],
  );

  const openConversation = useCallback(
    async (id: string, isCurrent?: () => boolean) => {
      const token = ++request.current;
      try {
        const conversation = await getConversation(apiKey, id);
        if (request.current !== token) return null;
        if (isCurrent && !isCurrent()) return null;
        conversationIdRef.current = id;
        setConversationId(id);
        return conversation;
      } catch (err) {
        if (request.current !== token) return null;
        if (isCurrent && !isCurrent()) return null;
        throw err;
      }
    },
    [apiKey],
  );

  const forgetConversation = useCallback(
    (id: string) => {
      setConversations(removeConversation(principalId, id));
      if (conversationIdRef.current !== id) return false;
      request.current += 1;
      conversationIdRef.current = null;
      setConversationId(null);
      return true;
    },
    [principalId],
  );

  const startNewConversation = useCallback(() => {
    request.current += 1;
    conversationIdRef.current = null;
    setConversationId(null);
  }, []);

  return {
    conversationId,
    conversations,
    ensureConversation,
    openConversation,
    forgetConversation,
    startNewConversation,
  };
}
