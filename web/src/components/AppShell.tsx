import type { ReactNode } from 'react';
import { MonitorIcon, MoonIcon, SunIcon } from 'lucide-react';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarInset,
  SidebarProvider,
  SidebarTrigger,
} from '@/components/ui/sidebar';
import { cn } from '@/lib/utils';
import { useIsMobile } from '../hooks/use-mobile';
import { isThemeChoice, useTheme, type ThemeChoice } from '../theme';
import { Toaster } from './ui/sonner';

interface AppShellProps {
  principalName: string;
  onSignOut: () => void;
  sidebarContent?: ReactNode;
  headerAction?: ReactNode;
  sourcePanel?: ReactNode;
  children: ReactNode;
}

const THEMES: ReadonlyArray<{
  value: ThemeChoice;
  label: string;
  icon: typeof MonitorIcon;
}> = [
  { value: 'system', label: 'System', icon: MonitorIcon },
  { value: 'light', label: 'Light', icon: SunIcon },
  { value: 'dark', label: 'Dark', icon: MoonIcon },
];

function ThemeMenu() {
  const { theme, setTheme } = useTheme();
  const Icon = (THEMES.find((option) => option.value === theme) ?? THEMES[0]).icon;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" className="w-full justify-start gap-2 px-2">
          <Icon />
          Theme
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="start" className="w-40">
        <DropdownMenuRadioGroup
          value={theme}
          onValueChange={(value) => {
            if (isThemeChoice(value)) setTheme(value);
          }}
        >
          {THEMES.map((option) => (
            <DropdownMenuRadioItem key={option.value} value={option.value}>
              {option.label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * AppShell is the app frame: a collapsible left sidebar, the main column and
 * an optional source panel. On phone widths the sidebar becomes a sheet.
 */
export function AppShell({
  principalName,
  onSignOut,
  sidebarContent,
  headerAction,
  sourcePanel,
  children,
}: AppShellProps) {
  const isMobile = useIsMobile();
  const panelOpen = sourcePanel != null;

  return (
    <SidebarProvider>
      <Sidebar>
        <SidebarHeader>
          <div className="flex items-center gap-2 px-2 py-1">
            <span className="flex size-7 items-center justify-center rounded-md bg-primary text-xs font-bold text-primary-foreground">
              T
            </span>
            <span className="text-base font-semibold md:hidden">Trelis</span>
            <h1 className="hidden text-base font-semibold md:block">Trelis</h1>
          </div>
        </SidebarHeader>
        <SidebarContent>{sidebarContent}</SidebarContent>
        <SidebarFooter>
          <div className="px-2 py-1">
            <p className="text-xs text-muted-foreground">Signed in as</p>
            <p className="truncate text-sm font-medium">{principalName}</p>
          </div>
          <ThemeMenu />
          <Button variant="outline" className="w-full justify-start" onClick={onSignOut}>
            Sign out
          </Button>
        </SidebarFooter>
      </Sidebar>
      <SidebarInset
        className={cn(
          'h-svh overflow-hidden transition-[padding] ease-in-out',
          panelOpen && !isMobile ? 'pr-(--source-panel-width) duration-500' : 'duration-300',
        )}
      >
        <header className="flex h-14 shrink-0 items-center gap-2 border-b px-3">
          <SidebarTrigger />
          <h1 className="text-sm font-medium md:hidden">Trelis</h1>
          {headerAction && (
            <div className="ml-auto flex items-center gap-2">{headerAction}</div>
          )}
        </header>
        <div className="flex min-h-0 flex-1 flex-col">{children}</div>
      </SidebarInset>
      {sourcePanel}
      <Toaster />
    </SidebarProvider>
  );
}
