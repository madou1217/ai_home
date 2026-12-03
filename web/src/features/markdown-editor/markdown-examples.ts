export const examples = [
  {
    name: '研究笔记', features: '行内公式 · 分式 · 矩阵',
    text: String.raw`# 最小二乘笔记

当数据存在噪声时，可以选择让残差平方和最小的参数。设观测为 $y_i$，预测为 $w x_i + b$。

## 损失函数

$$
J(w,b)=\frac{1}{n}\sum_{i=1}^{n}\left(y_i-(wx_i+b)\right)^2
$$

## 两次观测

$$
X=\begin{bmatrix}1 & 1\\2 & 1\end{bmatrix},\quad
y=\begin{bmatrix}3\\5\end{bmatrix}
$$

代入 $w=2$、$b=1$，两次预测分别为 3 和 5。`,
  },
  {
    name: '交付流程', features: '流程图 · 分支 · 清单',
    text: `# 发布流程

## 变更如何到达用户

~~~mermaid
flowchart LR
  A[提交修改] --> B{验收通过?}
  B -->|通过| C[发布]
  B -->|修订| A
  C --> D[回访]
~~~

## 发布前核对

- [x] 检查版本号
- [ ] 在另一台机器打开交付物
- [ ] 记录回退版本`,
  },
  {
    name: '接口设计', features: '时序图 · JSON · 引用',
    text: `# 离线文档同步

~~~mermaid
sequenceDiagram
  participant E as 编辑器
  participant S as 文档服务
  E->>S: 提交修订 12
  S-->>E: 保存成功
  E->>S: 读取最新版本
  S-->>E: 返回修订 13
~~~

## 响应示例

~~~json
{"document": "research-notes", "revision": 13, "saved": true}
~~~

> [!IMPORTANT]
> 并发修改时应保留两个版本，供作者比较。`,
  },
  {
    name: '项目排期', features: '甘特图 · 里程碑',
    text: `# 小型展览筹备

~~~mermaid
gantt
  title 展览倒计时
  dateFormat YYYY-MM-DD
  section 策划
  展品确认 :a1, 2026-06-01, 3d
  场地布置 :a2, after a1, 4d
  section 开幕
  灯光联调 :after a2, 2d
  开幕日 :milestone, 2026-06-10, 0d
~~~

## 负责人

| 环节 | 交付物 | 状态 |
| --- | --- | --- |
| 策划 | 展品清单 | [x] |
| 布置 | 空间布局 | [ ] |`,
  },
  {
    name: '阅读札记', features: '脚注 · 引用 · 分节',
    text: `# 潮汐观察手记

清晨的水面比傍晚更平静。仅凭岸线照片难以判断潮差，还要记录拍摄时间。[^tide]

## 现场记录

> 日照从礁石顶端移到刻度尺时，我们完成了第二次测量。

> [!TIP]
> 在同一根测杆、相同视角下记录读数，方便日后比较。

## 后续问题

1. 下次大潮时，测点是否仍可达？
2. 风向是否改变了表面波纹？

[^tide]: 潮差为同一潮汐周期内相邻高潮与低潮的水位差。`,
  },
  {
    name: '技术备忘', features: '代码高亮 · 表格 · 任务',
    text: `# 文档索引

## 按最近修改时间排序

~~~typescript
interface Entry { title: string; updated: number }
function recent(entries: Entry[]) {
  return [...entries].sort((a, b) => b.updated - a.updated)
}
~~~

| 操作 | 预期结果 |
| :--- | :--- |
| 新建并输入标题 | 出现在文档库顶部 |
| 切换后返回 | 能继续编辑 |

- [ ] 检查中文文件名
- [ ] 尝试导出独立网页`,
  },
  {
    name: '调查摘要', features: '饼图 · 百分比 · 结论',
    text: `# 阅读方式小调查

## 三十份回答

~~~mermaid
pie showData
  title 阅读载体
  "纸书" : 12
  "电子书" : 10
  "有声书" : 8
~~~

## 观察

纸书占 $12/30=40\\%$。下一轮将对通勤时间单独分组。`,
  },
];
