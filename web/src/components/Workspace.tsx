import { useCallback, useEffect, useRef, useState } from 'react';

import {
  ASK_PATH,
  DOCUMENTS_PATH,
  MCP_SERVERS_PATH,
  useRoute,
} from '../hooks/useRoute';
import { useSources } from '../sources';
import type { Principal, SelectedSource } from '../types';
import { useConversation } from '../useConversation';
import { AppShell } from './AppShell';
import { AskScreen, type AskScreenHandle } from './AskScreen';
import { DocumentsPage } from './DocumentsPage';
import { McpServersPage } from './McpServersPage';
import { SourcePanel } from './SourcePanel';
import { WorkspaceSidebar } from './WorkspaceSidebar';

interface WorkspaceProps {
  apiKey: string;
  principal: Principal;
  onSignOut: () => void;
  onUnauthorized: () => void;
}

/**
 * Workspace is the signed-in frame: the sidebar, the route and the open
 * Conversation. The Ask view and the Documents page stay mounted once visited
 * so a stream or an ingest keeps running while the other view is shown.
 */
export function Workspace({
  apiKey,
  principal,
  onSignOut,
  onUnauthorized,
}: WorkspaceProps) {
  const { path, page, navigate, replace, setPage, navigationToken } = useRoute();
  const [visitedDocuments, setVisitedDocuments] = useState(
    () => path === DOCUMENTS_PATH,
  );
  const [selectedSource, setSelectedSource] = useState<SelectedSource | null>(
    null,
  );
  const [announcement, setAnnouncement] = useState('');
  const askRef = useRef<AskScreenHandle | null>(null);
  const sources = useSources(apiKey, onUnauthorized);
  const {
    conversationId,
    conversations,
    ensureConversation,
    openConversation,
    forgetConversation,
    startNewConversation: beginConversation,
  } = useConversation(apiKey, principal.id);

  const askVisible =
    path === ASK_PATH || (!principal.operator && path === MCP_SERVERS_PATH);
  const documentsVisible = path === DOCUMENTS_PATH;
  const mcpServersVisible = principal.operator && path === MCP_SERVERS_PATH;
  const documentsMounted = visitedDocuments || documentsVisible;

  useEffect(() => {
    if (documentsVisible) setVisitedDocuments(true);
  }, [documentsVisible]);

  useEffect(() => {
    if (!principal.operator && path === MCP_SERVERS_PATH) {
      replace(ASK_PATH);
    }
  }, [principal.operator, path, replace]);

  useEffect(() => {
    if (!askVisible) setSelectedSource(null);
  }, [askVisible]);

  const selectSource = useCallback(
    (source: SelectedSource) => setSelectedSource(source),
    [],
  );
  const closeSource = useCallback(() => setSelectedSource(null), []);

  const startNewConversation = useCallback(() => {
    beginConversation();
    askRef.current?.resetConversation();
    navigate(ASK_PATH);
  }, [beginConversation, navigate]);

  const openDocuments = useCallback(() => {
    navigate(DOCUMENTS_PATH);
  }, [navigate]);

  const openMcpServers = useCallback(() => {
    navigate(MCP_SERVERS_PATH);
  }, [navigate]);

  const openRecent = useCallback(
    async (id: string) => {
      const token = navigationToken();
      const opened = await openConversation(
        id,
        () => navigationToken() === token,
      );
      if (!opened) return false;
      askRef.current?.showConversation(opened);
      navigate(ASK_PATH);
      return true;
    },
    [navigate, navigationToken, openConversation],
  );

  const handleConversationGone = useCallback(
    (id: string) => {
      if (forgetConversation(id)) askRef.current?.resetConversation();
    },
    [forgetConversation],
  );

  return (
    <AppShell
      principalName={principal.name}
      onSignOut={onSignOut}
      headerTitle={
        documentsVisible
          ? 'Documents'
          : mcpServersVisible
            ? 'MCP Servers'
            : 'Trelis'
      }
      sidebarContent={
        <WorkspaceSidebar
          view={path}
          operator={principal.operator}
          conversations={conversations}
          activeId={conversationId}
          onNewConversation={startNewConversation}
          onDocuments={openDocuments}
          onMcpServers={openMcpServers}
          onOpen={openRecent}
          onGone={handleConversationGone}
          onUnauthorized={onUnauthorized}
        />
      }
      sourcePanel={
        askVisible && selectedSource ? (
          <SourcePanel
            key={selectedSource.documentId}
            apiKey={apiKey}
            source={selectedSource}
            sources={sources}
            onSelectSource={selectSource}
            onClose={closeSource}
            onUnauthorized={onUnauthorized}
          />
        ) : undefined
      }
    >
      <div
        className="sr-only"
        role="status"
        aria-live="polite"
        aria-atomic="true"
        data-slot="answer-status"
      >
        {announcement}
      </div>
      <div
        className={askVisible ? 'flex min-h-0 flex-1 flex-col' : undefined}
        hidden={!askVisible}
      >
        <AskScreen
          ref={askRef}
          apiKey={apiKey}
          active={askVisible}
          onUnauthorized={onUnauthorized}
          onAnnounce={setAnnouncement}
          sources={sources}
          selectedSource={selectedSource}
          onOpenSource={selectSource}
          onCloseSource={closeSource}
          ensureConversation={ensureConversation}
          forgetConversation={forgetConversation}
        />
      </div>
      {documentsMounted && (
        <div
          className={
            documentsVisible ? 'flex min-h-0 flex-1 flex-col' : undefined
          }
          hidden={!documentsVisible}
        >
          <DocumentsPage
            apiKey={apiKey}
            principal={principal}
            active={documentsVisible}
            page={page}
            onPageChange={setPage}
            onUnauthorized={onUnauthorized}
          />
        </div>
      )}
      {mcpServersVisible && (
        <div className="flex min-h-0 flex-1 flex-col">
          <McpServersPage
            apiKey={apiKey}
            onUnauthorized={onUnauthorized}
          />
        </div>
      )}
    </AppShell>
  );
}
