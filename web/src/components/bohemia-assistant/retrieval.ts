import type { IDataset } from '@/interfaces/database/dataset';
import { ActionFence } from './actions';

export type BohemiaMode = 'guide' | 'keyword';

export const mentionsConnection = (question: string) =>
  /连接|连上|接上|接入|绑定|挂载|断开|取消关联/.test(question);

/** Connection status and actions use the current user's catalog and chat bindings. */
export function connectionReply(
  question: string,
  datasets: Pick<IDataset, 'id' | 'name' | 'document_count'>[],
  connected: string[],
): string | undefined {
  if (!mentionsConnection(question)) return;
  const normalized = question.toLowerCase();
  const matches = datasets.filter((d) =>
    normalized.includes(d.name.toLowerCase()),
  );
  if (!matches.length) {
    if (
      /(?:连接|接入|绑定).{0,8}(?:哪些|哪几个|什么).{0,6}(?:知识库|库)|哪些.{0,8}(?:库).{0,8}(?:连接|接入)/.test(
        question,
      )
    ) {
      const names = datasets
        .filter((d) => connected.includes(d.id))
        .map((d) => '「' + d.name + '」');
      return names.length
        ? '当前已连接' + names.join('、') + '。'
        : '当前还没有连接知识库。';
    }
    if (
      /(?:怎么|如何|怎样).*(?:连接|接入|绑定).*知识库|知识库.*(?:怎么|如何|怎样).*(?:连接|接入|绑定)/.test(
        question,
      )
    ) {
      return '点面板顶部的知识库按钮，选中要连接的库。显示「已连接」后就能提问。Markdown 和文本原件可以直接检索，飞书表格原件可以按记录查询。';
    }
    return;
  }
  // A service can itself have connections. Only answer a catalog question here.
  if (!/知识库/.test(question)) {
    const subjectRemoved = matches.reduce(
      (s, d) => s.replace(d.name.toLowerCase(), ''),
      normalized,
    );
    if (
      /(?:连接|接入|绑定|断开)\s*(?:到|的|了)?\s*[\p{L}\p{N}_-]{2,}/u.test(
        subjectRemoved.replace(
          /(?:了吗|了么|了没|吗|么|没有|一下|了|吧|啊|呢)[？?！!。\s]*$/,
          '',
        ),
      )
    )
      return;
  }
  return matches
    .map((d) => {
      const active = connected.includes(d.id);
      const remove = /断开|取消关联|解除绑定/.test(question);
      if (active && !remove)
        return '「' + d.name + '」已经连接。你可以直接问我里面的资料。';
      if (!active && remove) return '「' + d.name + '」当前未连接。';
      if (!active && !d.document_count)
        return '「' + d.name + '」里还没有文件，添加资料后就能连接。';
      const action = {
        type: 'connect_datasets',
        add: remove ? [] : [d.id],
        remove: remove ? [d.id] : [],
      };
      const lead = remove
        ? '已连接，确认后可断开。'
        : '目前未连接，有 ' + d.document_count + ' 份文件。确认后就能连接。';
      return (
        '「' +
        d.name +
        '」' +
        lead +
        '\n\n' +
        '```' +
        ActionFence +
        '\n' +
        JSON.stringify(action) +
        '\n```'
      );
    })
    .join('\n\n');
}

export function bohemiaQuery(
  raw: string,
  connected: boolean,
  previous?: BohemiaMode,
): { mode: BohemiaMode; question: string } {
  const question = raw.trim();
  const explicit = /^(查资料|查知识库|平台帮助)[：:]\s*(.+)$/s.exec(question);
  if (explicit)
    return {
      mode: explicit[1] === '平台帮助' ? 'guide' : 'keyword',
      question: explicit[2],
    };
  if (
    previous &&
    /^(其中|那天|当天|同一天|下一页|再详细|继续|next page)/i.test(question)
  )
    return { mode: previous, question };
  const platformAction =
    /(?:创建|新建|连接|接入|断开|添加|导入|配置|设置|切换|打开|上传|解析).{0,22}(?:知识库|模型|助手|页面|仓库|连接器)|(?:怎么|如何).{0,12}(?:导入|解析|上传|配置|连接)/;
  if (
    platformAction.test(question) &&
    (!connected ||
      /知识库|平台|页面|连接器|助手|模型设置|配置模型|代码仓库/.test(question))
  )
    return { mode: 'guide', question };
  if (
    /^(?:当前|平台|我的)?(?:默认模型|模型提供商|平台设置)|(?:第二大脑|这个平台|波西米亚).{0,12}(?:怎么用|如何使用|有哪些功能)|怎么.{0,8}(?:创建聊天|加入团队|设置记忆)/.test(
      question,
    )
  )
    return { mode: 'guide', question };
  return { mode: 'keyword', question };
}
