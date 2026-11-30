import { useState } from 'react';
import { Files, Plus, Server } from 'lucide-react';

import { describeError, isNotFound, isUnauthorized } from '../api/client';
import {
  CONVERSATION_GONE_NOTICE,
  type StoredConversation,
} from '../conversations';
import {
  ASK_PATH,
  DOCUMENTS_PATH,
  MCP_SERVERS_PATH,
  type RoutePath,
} from '../hooks/useRoute';
import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from './ui/sidebar';

interface WorkspaceSidebarProps {
  view: RoutePath;
  operator: boolean;
  conversations: StoredConversation[];
  activeId: string | null;
  onNewConversation: () => void;
  onDocuments: () => void;
  onMcpServers: () => void;
  onOpen: (id: string) => Promise<boolean>;
  onGone: (id: string) => void;
  onUnauthorized: () => void;
}

/**
 * WorkspaceSidebar offers New conversation and the Documents page, MCP Servers
 * to an operator, then lists the Principal's recent Conversations. A pick on a
 * phone closes the sheet.
 */
export function WorkspaceSidebar({
  view,
  operator,
  conversations,
  activeId,
  onNewConversation,
  onDocuments,
  onMcpServers,
  onOpen,
  onGone,
  onUnauthorized,
}: WorkspaceSidebarProps) {
  const { isMobile, setOpenMobile } = useSidebar();
  const [opening, setOpening] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');

  function closeMobile() {
    if (isMobile) setOpenMobile(false);
  }

  function pick(action: () => void) {
    setNotice('');
    setError('');
    action();
    closeMobile();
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

  return (
    <>
      <SidebarGroup className="shrink-0">
        <SidebarGroupContent>
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton onClick={() => pick(onNewConversation)}>
                <Plus />
                <span>New conversation</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
            <SidebarMenuItem>
              <SidebarMenuButton
                isActive={view === DOCUMENTS_PATH}
                onClick={() => pick(onDocuments)}
              >
                <Files />
                <span>Documents</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
            {operator && (
              <SidebarMenuItem>
                <SidebarMenuButton
                  isActive={view === MCP_SERVERS_PATH}
                  onClick={() => pick(onMcpServers)}
                >
                  <Server />
                  <span>MCP Servers</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            )}
          </SidebarMenu>
        </SidebarGroupContent>
      </SidebarGroup>

      <SidebarGroup className="shrink-0">
        <SidebarGroupLabel>Recent</SidebarGroupLabel>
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
                    isActive={view === ASK_PATH && conversation.id === activeId}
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
    </>
  );
}
