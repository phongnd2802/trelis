import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { jsonResponse, stubFetch } from '../test/http';
import type { DocumentRow, Principal } from '../types';
import { UploadDialog } from './UploadDialog';

const principal: Principal = {
  id: 'principal-1',
  name: 'alice',
  operator: false,
  groups: [{ id: 'group-1', name: 'legal' }],
};

const uploaded: DocumentRow = {
  id: 'doc-new',
  title: 'New Note',
  file_name: 'note.md',
  file_type: 'md',
  file_size: 5,
  parse_status: 'pending',
  owned: true,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};

function renderDialog(overrides: Partial<React.ComponentProps<typeof UploadDialog>> = {}) {
  return render(
    <UploadDialog
      apiKey="secret"
      principal={principal}
      open
      onOpenChange={vi.fn()}
      onUnauthorized={vi.fn()}
      onUploaded={vi.fn()}
      onDuplicate={vi.fn()}
      eventsByDocument={{}}
      {...overrides}
    />,
  );
}

async function chooseFile(user: ReturnType<typeof userEvent.setup>) {
  await user.upload(
    screen.getByLabelText('Source File'),
    new File(['hello'], 'note.md', { type: 'text/markdown' }),
  );
}

describe('UploadDialog', () => {
  it('uploads the typed Principals, quick-picked Groups and Everyone switch', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: uploaded }));
    const onUploaded = vi.fn();
    const user = userEvent.setup();
    renderDialog({ onUploaded });

    await chooseFile(user);
    const principals = screen.getByLabelText('Principals');
    await user.type(principals, ' bob {Enter}carol, bob,{Enter}');
    await user.click(screen.getByRole('button', { name: 'legal' }));
    await user.click(screen.getByRole('switch', { name: 'Everyone' }));
    await user.click(screen.getByRole('button', { name: 'Upload' }));

    await waitFor(() => expect(onUploaded).toHaveBeenCalledWith(uploaded));
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/documents');
    const body = init.body as FormData;
    expect(body.get('principals')).toBe('bob,carol');
    expect(body.get('groups')).toBe('legal');
    expect(body.get('everyone')).toBe('true');
  });

  it('adds typed Principal and Group names on submit without Enter', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ success: true, data: uploaded }));
    const user = userEvent.setup();
    renderDialog();

    await chooseFile(user);
    await user.type(screen.getByLabelText('Principals'), 'bob');
    await user.type(screen.getByLabelText('Groups'), 'legal');
    await user.click(screen.getByRole('button', { name: 'Upload' }));

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    const body = (fetchMock.mock.calls[0] as [string, RequestInit])[1].body as FormData;
    expect(body.get('principals')).toBe('bob');
    expect(body.get('groups')).toBe('legal');
  });

  it('shows the server message of a rejected upload and keeps the input', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: false,
          error: { code: 1000, message: 'Invalid access list: principal ghost not found' },
        },
        400,
      ),
    );
    const user = userEvent.setup();
    renderDialog();

    await chooseFile(user);
    await user.type(screen.getByLabelText('Principals'), 'ghost{Enter}');
    await user.click(screen.getByRole('button', { name: 'Upload' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Invalid access list: principal ghost not found',
    );
    expect(screen.getByRole('button', { name: 'Remove ghost' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Upload' })).toBeInTheDocument();
  });

  it('points at the earlier Document on a duplicate upload', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          success: false,
          message: 'Document already exists: note.md',
          data: { ...uploaded, id: 'doc-earlier', title: 'Earlier Notes' },
          code: 'duplicate_document',
        },
        409,
      ),
    );
    const onDuplicate = vi.fn();
    const user = userEvent.setup();
    renderDialog({ onDuplicate });

    await chooseFile(user);
    await user.click(screen.getByRole('button', { name: 'Upload' }));

    expect(
      await screen.findByText(/You already uploaded this Source File as/),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Earlier Notes' }));

    expect(onDuplicate).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'doc-earlier', title: 'Earlier Notes' }),
    );
  });

  it('reports a 401 to the app', async () => {
    const fetchMock = stubFetch();
    fetchMock.mockResolvedValue(jsonResponse({ error: 'invalid API key' }, 401));
    const onUnauthorized = vi.fn();
    const user = userEvent.setup();
    renderDialog({ onUnauthorized });

    await chooseFile(user);
    await user.click(screen.getByRole('button', { name: 'Upload' }));

    await waitFor(() => expect(onUnauthorized).toHaveBeenCalledTimes(1));
  });
});
