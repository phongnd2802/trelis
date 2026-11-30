import { useState } from 'react';
import { Plus } from 'lucide-react';

import { describeError, isNotFound, isUnauthorized } from '../api/client';
import {
  CONVERSATION_GONE_NOTICE,
  type StoredConversation,
} from '../conversations';
import { Button } from './ui/button';
import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from './ui/sidebar';

interface ConversationsSidebarProps {
  conversations: StoredConversation[];
  activeId: string | null;
  onOpen: (id: string) => Promise<boolean>;
  onNew: () => void;
  onGone: (id: string) => void;
  onUnauthorized: () => void;
}

/**
 * ConversationsSidebar lists the Principal's recent Conversations, reopens one
 * with its turns, and starts a new one.
 */
export function ConversationsSidebar({
  conversations,
  activeId,
  onOpen,
  onNew,
  onGone,
  onUnauthorized,
}: ConversationsSidebarProps) {
  const { isMobile, setOpenMobile } = useSidebar();
  const [opening, setOpening] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');

  function closeMobile() {
    if (isMobile) setOpenMobile(false);
  }

  async function open(conversation: StoredConversation) {
    setOpening(conversation.id);
    setNotice('');
    setError('');
    try {
      const opened = await onOpen(conversation.id);
      if (opened) closeMobile();
    } catch (err) {
      if (isUnauthorized(err)) {
        onUnauthorized();
        return;
      }
      if (isNotFound(err)) {
        onGone(conversation.id);
        setNotice(CONVERSATION_GONE_NOTICE);
        return;
      }
      setError(describeError(err));
    } finally {
      setOpening(null);
    }
  }

  function startNew() {
    setNotice('');
    setError('');
    onNew();
    closeMobile();
  }

  return (
    <SidebarGroup className="shrink-0">
      <div className="flex items-center justify-between gap-2 px-2">
        <SidebarGroupLabel className="h-auto px-0">Conversations</SidebarGroupLabel>
        <Button
          variant="outline"
          size="xs"
          aria-label="New conversation"
          onClick={startNew}
        >
          <Plus />
          New
        </Button>
      </div>
      <SidebarGroupContent>
        {conversations.length === 0 ? (
          <p className="px-2 py-1 text-sm text-muted-foreground">
            No conversations yet
          </p>
        ) : (
          <SidebarMenu>
            {conversations.map((conversation) => (
              <SidebarMenuItem key={conversation.id}>
                <SidebarMenuButton
                  isActive={conversation.id === activeId}
                  title={conversation.title}
                  disabled={opening === conversation.id}
                  data-conversation-id={conversation.id}
                  onClick={() => {
                    void open(conversation);
                  }}
                >
                  <span>{conversation.title}</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            ))}
          </SidebarMenu>
        )}

        {notice && (
          <p role="status" className="px-2 py-1 text-sm text-muted-foreground">
            {notice}
          </p>
        )}
        {error && (
          <p role="alert" className="px-2 py-1 text-sm text-destructive">
            {error}
          </p>
        )}
      </SidebarGroupContent>
    </SidebarGroup>
  );
}
