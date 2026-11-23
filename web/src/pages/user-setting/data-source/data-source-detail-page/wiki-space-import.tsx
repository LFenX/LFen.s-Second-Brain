import { Button } from '@/components/ui/button';
import { useFetchKnowledgeList } from '@/hooks/use-knowledge-request';
import { useFetchUserInfo } from '@/hooks/use-user-setting-request';
import { importWikiSpace } from '@/services/data-source-service';
import { useState, type ChangeEvent } from 'react';
import { useTranslation } from 'react-i18next';

export default function WikiSpaceImport({
  connectorId,
}: {
  connectorId: string;
}) {
  const { t } = useTranslation();
  const { data: user } = useFetchUserInfo();
  const { list, hasNextPage, fetchNextPage } = useFetchKnowledgeList();
  const [target, setTarget] = useState('');
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState('');
  const change = (event: ChangeEvent<HTMLSelectElement>) => {
    setTarget(event.target.value);
    setResult('');
  };
  const submit = async () => {
    setBusy(true);
    setResult('');
    try {
      const { data } = await importWikiSpace(connectorId, target);
      setResult(data.code === 0 ? t('setting.feishuWikiQueued') : data.message);
    } catch (err) {
      setResult(String(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="flex flex-wrap items-center gap-3">
      <label className="flex items-center gap-2">
        {t('setting.feishuWikiTarget')}
        <select
          className="rounded-md border border-border-button bg-bg-card p-2"
          value={target}
          onChange={change}
        >
          <option value="">{t('setting.feishuWikiChoose')}</option>
          {list
            .filter((k) => k.permission === 'me' && k.created_by === user?.id)
            .map((k) => (
              <option key={k.id} value={k.id}>
                {k.name}
              </option>
            ))}
        </select>
      </label>
      {hasNextPage && (
        <Button type="button" variant="outline" onClick={fetchNextPage}>
          {t('setting.feishuWikiMore')}
        </Button>
      )}
      <Button type="button" onClick={submit} disabled={!target || busy}>
        {t('setting.feishuWikiImport')}
      </Button>
      {result && <p role="status">{result}</p>}
    </section>
  );
}
