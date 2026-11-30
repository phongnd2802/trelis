import { useCallback, useEffect, useRef, useState } from 'react';

import { parsePageParam } from '../pagination';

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

/** readPage returns the page the address asks for, 1 off the Documents page. */
function readPage(path: RoutePath): number {
  if (path !== DOCUMENTS_PATH) return 1;
  return parsePageParam(window.location.search);
}

/** pageTarget is the address of one Documents page, page 1 without a query. */
function pageTarget(page: number): string {
  return page > 1 ? `${DOCUMENTS_PATH}?page=${page}` : DOCUMENTS_PATH;
}

/** currentAddress is the path and query the address bar shows. */
function currentAddress(): string {
  return `${window.location.pathname}${window.location.search}`;
}

/** PageChange opens one Documents page, or rewrites the current entry when asked. */
export type PageChange = (page: number, options?: { replace?: boolean }) => void;

/** Route is the open view, its page, its navigation token and the way to navigate. */
export interface Route {
  path: RoutePath;
  /** page is the Documents page the address asks for, 1 on another view. */
  page: number;
  navigate: (path: RoutePath) => void;
  /** replace opens path by rewriting the current history entry. */
  replace: (path: RoutePath) => void;
  /**
   * setPage opens one Documents page, writing it into the address bar and
   * bumping the navigation token. It replaces the history entry when asked,
   * and page 1 carries no query.
   */
  setPage: PageChange;
  /**
   * navigationToken changes on every navigation, including a Back or a
   * navigation to the path already open, so an async pick can tell it was
   * overtaken.
   */
  navigationToken: () => number;
}

/**
 * useRoute reads the view and the Documents page out of the address bar,
 * navigates with pushState so the browser's back and forward buttons work,
 * and treats an unknown path as the Ask view, replacing the address with /
 * while keeping its query.
 */
export function useRoute(): Route {
  const [path, setPath] = useState<RoutePath>(readPath);
  const [page, setPageState] = useState(() => readPage(readPath()));
  const token = useRef(0);

  useEffect(() => {
    const onPopState = () => {
      const nextPath = readPath();
      token.current += 1;
      setPath(nextPath);
      setPageState(readPage(nextPath));
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  useEffect(() => {
    if (window.location.pathname !== path) {
      window.history.replaceState(
        null,
        '',
        `${path}${window.location.search}`,
      );
    }
  }, [path]);

  const navigate = useCallback((next: RoutePath) => {
    token.current += 1;
    if (currentAddress() !== next) {
      window.history.pushState(null, '', next);
    }
    setPath(next);
    setPageState(1);
  }, []);

  const replace = useCallback((next: RoutePath) => {
    token.current += 1;
    window.history.replaceState(null, '', next);
    setPath(next);
    setPageState(1);
  }, []);

  const setPage = useCallback<PageChange>((next, options) => {
    token.current += 1;
    const target = pageTarget(next);
    if (currentAddress() !== target) {
      if (options?.replace) {
        window.history.replaceState(null, '', target);
      } else {
        window.history.pushState(null, '', target);
      }
    }
    setPath(DOCUMENTS_PATH);
    setPageState(next);
  }, []);

  const navigationToken = useCallback(() => token.current, []);

  return { path, page, navigate, replace, setPage, navigationToken };
}
