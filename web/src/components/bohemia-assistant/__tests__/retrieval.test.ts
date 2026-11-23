import { bohemiaQuery, connectionReply } from '../retrieval';

describe('Bohemia retrieval', () => {
  const catalog = [
    { id: '1', name: 'LFen-test', document_count: 1 },
    { id: '2', name: 'lgmon', document_count: 10 },
  ];
  it('uses live bindings independently of word order or chunk count', () => {
    expect(
      connectionReply('LFen-test知识库你能够连接吗', catalog, ['1']),
    ).toContain('已经连接');
    expect(connectionReply('你能接入 lgmon 吗', catalog, ['1'])).toContain(
      '"add":["2"]',
    );
    expect(connectionReply('绑定了哪些知识库', catalog, ['2'])).toBe(
      '当前已连接「lgmon」。',
    );
    expect(connectionReply('LFen是干啥的', catalog, ['1'])).toBeUndefined();
    expect(
      connectionReply('lgmon 如何连接数据库', catalog, ['2']),
    ).toBeUndefined();
    expect(bohemiaQuery('lgmon 如何连接数据库', true).mode).toBe('keyword');
  });
  it.each(['请问我有几个AI账号', '“AICS 11月20日主要有哪些客诉'])(
    'keeps %s local even before a dataset is connected',
    (question) => {
      expect(bohemiaQuery(question, false).mode).toBe('keyword');
    },
  );
  it('distinguishes platform actions, source questions and follow-ups', () => {
    expect(bohemiaQuery('怎么连接 AICS 知识库', true).mode).toBe('guide');
    expect(bohemiaQuery('合同编号', true).mode).toBe('keyword');
    expect(bohemiaQuery('这份简历里用过哪些模型', true).mode).toBe('keyword');
    expect(bohemiaQuery('下一页', true, 'keyword').mode).toBe('keyword');
    expect(bohemiaQuery('查资料：默认模型', false)).toEqual({
      mode: 'keyword',
      question: '默认模型',
    });
  });
});
