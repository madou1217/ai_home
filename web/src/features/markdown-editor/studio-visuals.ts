import coverArchitecture from '@/assets/studio/studio-cover-architecture.webp';
import coverResearch from '@/assets/studio/studio-cover-research.webp';
import coverWorkflow from '@/assets/studio/studio-cover-workflow.webp';
import coverAnalytics from '@/assets/studio/studio-cover-analytics.webp';

export interface StudioFeaturedTemplate {
  exampleName: string;
  title: string;
  subtitle: string;
  tag: string;
  accent: 'cyan' | 'violet' | 'emerald' | 'indigo';
  cover: string;
  badges: string[];
}

export const STUDIO_FEATURED_TEMPLATES: StudioFeaturedTemplate[] = [
  {
    exampleName: '接口设计',
    title: '系统架构与接口设计',
    subtitle: '时序图、协议载荷与关键告警呼出块一体化排布',
    tag: 'ARC // 01',
    accent: 'cyan',
    cover: coverArchitecture,
    badges: ['Mermaid', 'JSON', 'Callout'],
  },
  {
    exampleName: '研究笔记',
    title: '光学公式与研究笔记',
    subtitle: '行内变量、分式矩阵与 KaTeX 精密数学排版',
    tag: 'LAB // 02',
    accent: 'violet',
    cover: coverResearch,
    badges: ['KaTeX', 'Matrix', 'Prose'],
  },
  {
    exampleName: '交付流程',
    title: '发布流程与里程碑',
    subtitle: '可视化流程图分支与交互式核对清单联动追踪',
    tag: 'OPS // 03',
    accent: 'indigo',
    cover: coverWorkflow,
    badges: ['Flowchart', 'Checklist', 'Stages'],
  },
  {
    exampleName: '技术备忘',
    title: '工程备忘与数据摘要',
    subtitle: '统一语法高亮引擎、结构化表格与发布导出',
    tag: 'LOG // 04',
    accent: 'emerald',
    cover: coverAnalytics,
    badges: ['TypeScript', 'Table', 'Export'],
  },
];

const EXAMPLE_COVER_MAP: Record<string, string> = {
  '接口设计': coverArchitecture,
  '研究笔记': coverResearch,
  '交付流程': coverWorkflow,
  '项目排期': coverWorkflow,
  '阅读札记': coverResearch,
  '技术备忘': coverAnalytics,
  '调查摘要': coverAnalytics,
};

export function coverForExample(name: string): string {
  return EXAMPLE_COVER_MAP[name] || coverArchitecture;
}
