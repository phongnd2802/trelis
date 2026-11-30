import { useCallback, useEffect, useRef, useState } from 'react';

/** RoutePath is one view the workspace can show. */
export type RoutePath = '/' | '/documents' | '/mcp-servers';

/** ASK_PATH is the route of the Ask view. */
export const ASK_PATH: RoutePath = '/';

/** DOCUMENTS_PATH is the route of the Documents page. */
export const DOCUMENTS_PATH: RoutePath = '/documents';

/** MCP_SERVERS_PATH is the route of the MCP Servers page. */
export const MCP_SERVERS_PATH: RoutePath = '/mcp-servers';

function readPath(): RoutePath {
  switch (window.location.pathname) {
    case DOCUMENTS_PATH:
      return DOCUMENTS_PATH;
    case MCP_SERVERS_PATH:
      return MCP_SERVERS_PATH;
    default:
      return ASK_PATH;
  }
}

/** Route is the open view, its navigation token and the way to navigate. */
export interface Route {
  path: RoutePath;
  navigate: (path: RoutePath) => void;
  /** replace opens path by rewriting the current history entry. */
  replace: (path: RoutePath) => void;
  /**
   * navigationToken changes on every navigation, including a Back or a
   * navigation to the path already open, so an async pick can tell it was
   * overtaken.
   */
  navigationToken: () => number;
}

/**
 * useRoute reads the view out of the address bar, navigates with pushState so
 * the browser's back and forward buttons work, and treats an unknown path as
 * the Ask view, replacing the address with /.
 */
export function useRoute(): Route {
  const [path, setPath] = useState<RoutePath>(readPath);
  const token = useRef(0);

  useEffect(() => {
    const onPopState = () => {
      token.current += 1;
      setPath(readPath());
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  useEffect(() => {
    if (window.location.pathname !== path) {
      window.history.replaceState(null, '', path);
    }
  }, [path]);

  const navigate = useCallback((next: RoutePath) => {
    token.current += 1;
    if (window.location.pathname !== next) {
      window.history.pushState(null, '', next);
    }
    setPath(next);
  }, []);

  const replace = useCallback((next: RoutePath) => {
    token.current += 1;
    window.history.replaceState(null, '', next);
    setPath(next);
  }, []);

  const navigationToken = useCallback(() => token.current, []);

  return { path, navigate, replace, navigationToken };
}
