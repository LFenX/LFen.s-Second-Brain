'use client';

import { AvatarNameDescription } from '@/components/avatar-name-description';
import { KnowledgeBaseFormField } from '@/components/knowledge-base-item';
import { LlmSettingFieldItems } from '@/components/llm-setting-items/next';
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { useTranslate } from '@/hooks/common-hooks';
import { prefixName } from '@/utils/form';
import { getDirAttribute } from '@/utils/text-direction';
import { useFormContext, useWatch } from 'react-hook-form';

interface ChatBasicSettingProps {
  prefix?: string;
  option?: Record<string, any>;
  hideName?: boolean;
  collapseOpen?: boolean;
  onCollapseOpenChange?: (open: boolean) => void;
}

export default function ChatBasicSetting({
  prefix = '',
  hideName = false,
  collapseOpen,
  onCollapseOpenChange,
}: ChatBasicSettingProps) {
  const { t } = useTranslate('chat');
  const form = useFormContext();

  const prologueValue = useWatch({
    control: form.control,
    name: prefixName(prefix, 'prompt_config.prologue'),
  });

  const modeField = prefixName(prefix, 'prompt_config.retrieval_mode');
  const retrievalMode = useWatch({ control: form.control, name: modeField });
  const keywordOnly = retrievalMode === 'keyword';
  const llmSettingPrefix = prefixName(prefix, 'llm_setting');

  return (
    <div className="space-y-8">
      {hideName || (
        <AvatarNameDescription
          avatarPresets
          avatarField={prefixName(prefix, 'icon')}
          nameField={prefixName(prefix, 'name')}
          descriptionField={prefixName(prefix, 'description')}
        />
      )}
      <LlmSettingFieldItems
        prefix={llmSettingPrefix}
        llmId={prefixName(prefix, 'llm_id')}
        showCollapse
        collapseOpen={collapseOpen}
        onCollapseOpenChange={onCollapseOpenChange}
      ></LlmSettingFieldItems>

      <FormField
        control={form.control}
        name={prefixName(prefix, 'prompt_config.prologue')}
        render={({ field }) => (
          <FormItem>
            <FormLabel tooltip={t('setAnOpenerTip')}>
              {t('setAnOpener')}
            </FormLabel>
            <FormControl>
              <Textarea
                {...field}
                dir={getDirAttribute(prologueValue || '')}
              ></Textarea>
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name={modeField}
        render={({ field }) => (
          <FormItem className="flex items-center gap-3">
            <FormLabel tooltip={t('keywordSearchHint')}>
              {t('keywordSearchOnly')}
            </FormLabel>
            <FormControl>
              <Switch
                checked={keywordOnly}
                onCheckedChange={(enabled) =>
                  field.onChange(enabled ? 'keyword' : 'hybrid')
                }
              />
            </FormControl>
          </FormItem>
        )}
      />
      <KnowledgeBaseFormField
        keywordOnly={keywordOnly || retrievalMode === 'guide'}
        name={prefixName(prefix, 'dataset_ids')}
      ></KnowledgeBaseFormField>
    </div>
  );
}
