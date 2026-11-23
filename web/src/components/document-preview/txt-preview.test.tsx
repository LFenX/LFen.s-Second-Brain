import request from '@/utils/request';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { Blob as NodeBlob } from 'node:buffer';
import { TextDecoder } from 'node:util';
import { TxtPreviewer } from './txt-preview';

jest.mock('@/utils/request', () => ({ __esModule: true, default: jest.fn() }));
jest.mock('@/services/file-manager-service', () => ({}));
jest.mock('react-i18next', () => {
  const t = (key: string) => key;
  return { useTranslation: () => ({ t }) };
});

const mockedRequest = jest.mocked(request);
const browserBlob = globalThis.Blob;
const browserDecoder = globalThis.TextDecoder;
beforeAll(() => Object.assign(globalThis, { Blob: NodeBlob, TextDecoder }));
afterAll(() =>
  Object.assign(globalThis, { Blob: browserBlob, TextDecoder: browserDecoder }),
);
beforeEach(() => mockedRequest.mockReset());

function respond(file: Blob, hasFilename = true) {
  mockedRequest.mockResolvedValueOnce({
    data: file,
    response: { ok: true, headers: { has: () => hasFilename } },
  });
}

it('pages a 31 MiB single-line JSON without splitting a surrogate pair or fetching twice', async () => {
  const prefix = '["' + 'a'.repeat(16381);
  const file = new Blob([
    prefix,
    '😀',
    'z'.repeat(32800698 - prefix.length - 6),
    '"]',
  ]);
  expect(file.size).toBe(32800698);
  respond(file);
  const { container } = render(<TxtPreviewer url="/preview/large" />);
  const next = await screen.findByRole('button', { name: 'common.nextPage' });
  expect(container.querySelector('pre')?.textContent).toBe(prefix);
  fireEvent.click(next);
  const page = container.querySelector('pre')?.textContent;
  expect(page?.startsWith('😀z')).toBe(true);
  expect(page!.length).toBeLessThanOrEqual(16385);
  fireEvent.click(screen.getByRole('button', { name: 'common.previousPage' }));
  expect(container.querySelector('pre')?.textContent).toBe(prefix);
  expect(mockedRequest).toHaveBeenCalledTimes(1);
});

it('renders a short file with an error-like JSON shape as original content', async () => {
  const value = '{"code":403,"message":"fixture"}';
  respond(new Blob([value]));
  render(<TxtPreviewer url="/preview/small" />);
  expect(await screen.findByText(value)).toBeInTheDocument();
  expect(screen.queryByRole('navigation')).toBeNull();
});

it('reports API and transport failures and clears the loading state', async () => {
  respond(new Blob(['{"code":102,"message":"document not found"}']), false);
  const { rerender } = render(<TxtPreviewer url="/preview/missing" />);
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'document not found',
  );
  mockedRequest.mockRejectedValueOnce(new Error('offline'));
  rerender(<TxtPreviewer url="/preview/offline" />);
  await waitFor(() =>
    expect(screen.getByRole('alert')).toHaveTextContent(
      'chunk.previewLoadFailed',
    ),
  );
});
