/*
 *  Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *      http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 */

import { Button } from '@/components/ui/button';
import { Spin } from '@/components/ui/spin';
import { decodeBlobText } from '@/utils/file-util';
import request from '@/utils/request';
import classNames from 'classnames';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';

const pageLength = 16 * 1024;

// Keep both halves of a UTF-16 surrogate pair on the same page.
function pageBoundary(text: string, offset: number) {
  const unit = text.charCodeAt(offset);
  if (unit >= 0xdc00 && unit <= 0xdfff) {
    return offset - 1;
  }
  return offset;
}

function businessError(text: string): string | undefined {
  // File responses carry Content-Disposition. Only inspect short JSON
  // responses without it, where the API can return an error with HTTP 200.
  if (text.length > pageLength || !text.trimStart().startsWith('{')) return;
  try {
    const body = JSON.parse(text);
    if (
      typeof body?.code === 'number' &&
      body.code !== 0 &&
      typeof body.message === 'string'
    ) {
      return body.message;
    }
  } catch {
    // Non-JSON text is valid preview content.
  }
}

type TxtPreviewerProps = { className?: string; url: string };
export const TxtPreviewer = ({ className, url }: TxtPreviewerProps) => {
  const { t } = useTranslation();
  const [text, setText] = useState('');
  const [loading, setLoading] = useState(Boolean(url));
  const [error, setError] = useState<string | null>(null);
  const [page, setPage] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    async function load() {
      setPage(0);
      setText('');
      setError(null);
      setLoading(Boolean(url));
      if (!url) return;
      try {
        const { data, response } = await request(url, {
          method: 'GET',
          responseType: 'blob',
          signal: controller.signal,
        });
        if (controller.signal.aborted) return;
        if (!response?.ok || !(data instanceof Blob)) throw new Error();
        const content = await decodeBlobText(data);
        if (controller.signal.aborted) return;
        const failure =
          !response.headers.has('Content-Disposition') &&
          businessError(content);
        if (failure) setError(failure);
        else setText(content);
      } catch {
        if (!controller.signal.aborted) setError(t('chunk.previewLoadFailed'));
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    }
    void load();
    return () => controller.abort();
  }, [url, t]);

  const totalPages = Math.ceil(text.length / pageLength);
  const visible = text.slice(
    pageBoundary(text, page * pageLength),
    pageBoundary(text, (page + 1) * pageLength),
  );
  return (
    <div
      className={classNames(
        'relative flex h-full w-full flex-col rounded-md border border-border-normal bg-background-paper p-4',
        className,
      )}
    >
      {loading && (
        <div className="absolute inset-0 flex items-center justify-center">
          <Spin />
        </div>
      )}
      {error && <p role="alert">{error}</p>}
      {totalPages > 1 && (
        <nav
          aria-label={t('common.preview')}
          className="mb-2 flex shrink-0 items-center justify-between gap-2"
        >
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={page === 0}
            onClick={() => setPage(page - 1)}
          >
            {t('common.previousPage')}
          </Button>
          <span aria-live="polite">
            {t('chunk.previewPage', { page: page + 1, total: totalPages })}
          </span>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={page + 1 >= totalPages}
            onClick={() => setPage(page + 1)}
          >
            {t('common.nextPage')}
          </Button>
        </nav>
      )}
      {!loading && !error && (
        <pre
          key={page}
          className="min-h-0 flex-1 overflow-auto whitespace-pre-wrap [overflow-wrap:anywhere] p-2"
        >
          {visible}
        </pre>
      )}
    </div>
  );
};
