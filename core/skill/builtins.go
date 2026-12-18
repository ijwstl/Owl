package skill

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

const builtinSeedMarkerFile = ".builtins_seeded_v1"

// BuiltinSkillTemplate describes a practical built-in SKILL.md seeded disabled by default.
type BuiltinSkillTemplate struct {
	Slug        string
	DisplayName string
	Description string
	Tags        []string
	Content     string
}

// BuiltinSkillTemplates returns Owl's curated practical skills (PPT, Word, Excel, PDF)
// that are seeded into Global Skills with their switches turned OFF by default.
func BuiltinSkillTemplates() []BuiltinSkillTemplate {
	out := make([]BuiltinSkillTemplate, len(builtinSkillCatalog))
	copy(out, builtinSkillCatalog)
	return out
}

var builtinSkillCatalog = []BuiltinSkillTemplate{
	{
		Slug:        "ppt-creator",
		DisplayName: "PPT 演示文稿制作",
		Description: "规划逻辑大纲、精炼每页核心论点，并结合 python-pptx / HTML 幻灯片规范生成排版美观的演示文稿。",
		Tags:        []string{"office", "ppt", "presentation", "slides"},
		Content: `---
name: ppt-creator
description: 规划逻辑清晰的 PPT 演示文稿大纲与页面排版，并生成可直接演示的 .pptx 文件或幻灯片脚本。
version: 1.0.0
tags:
  - office
  - ppt
  - slides
---

# PPT 演示文稿制作指南

当用户需要制作汇报、产品发布、技术方案或教学演示 PPT 时，遵循以下流程：

## 1. 明确受众与结构（金字塔原则）
- 先确认 **目标受众**、**汇报时长/页数**（默认 8~15 页）与 **核心结论**。
- 采用标准叙事骨架：封面 → 核心摘要（Executive Summary）→ 背景与痛点 → 方案架构 / 核心论点（每页 1 个主张）→ 数据佐证 / 案例 → 实施路线与行动项 → 结语 Q&A。

## 2. 单页视觉与信息密度规范
- **标题即结论**：每页标题应直接陈述该页核心洞察（例如「Q3 自动化率提升 38%」而非「Q3 数据」）。
- **少字留白**：正文每页不超过 3~5 条要点，每条 ≤ 20 字；避免大段文字堆砌，优先使用对比卡片、指标卡、流程图或数据表格。
- **视觉层次**：统一主色 + 1 个强调色 + 中性灰底，严格对齐栅格与边距；图表与文字保持 30% 以上留白。

## 3. 生成可交付 .pptx 文件
- 在任务模式下具备 Python 环境时，优先使用 python-pptx 编写脚本直接生成 16:9（13.333 × 7.5 英寸）标准 .pptx 文件：
  - 统一字体（中文优先思源黑体 / 微软雅黑 / PingFang SC，数字与英文使用 Inter / Arial）。
  - 为每页添加页码、统一的顶栏/底栏与演讲者备注（Speaker Notes）。
  - 如有数据对比，直接通过 CategoryChartData 插入原生可编辑图表或清晰表格。
- 若环境未安装 python-pptx，先向用户说明并提供安装命令或输出完整可执行的生成脚本与逐页大纲。
`,
	},
	{
		Slug:        "word-editor",
		DisplayName: "Word 文档编写与排版",
		Description: "撰写结构严谨的商业报告、技术方案与制度文档，并支持通过 python-docx 输出规范排版的 .docx 文件。",
		Tags:        []string{"office", "word", "docx", "document"},
		Content: `---
name: word-editor
description: 撰写与排版规范的商业报告、技术方案、会议纪要及合同草稿，并生成标准 .docx Word 文档。
version: 1.0.0
tags:
  - office
  - word
  - docx
---

# Word 文档编写与排版指南

当用户需要起草、润色或导出 .docx 正式文档时，遵循以下规范：

## 1. 文档结构设计
- 按文档类型选用合适骨架：
  - **方案 / 报告类**：封面信息 → 摘要 → 背景与目标 → 详细设计 / 分析 → 风险与对策 → 实施计划 → 附录。
  - **会议纪要类**：会议元信息（时间/参会人/议题）→ 核心决议 → 待办行动项（负责人 + 截止日期表格）。
  - **制度 / SOP 类**：适用范围 → 术语定义 → 角色职责 → 标准流程步骤 → 异常处理。

## 2. 排版与可读性标准
- 严格使用标题层级（Heading 1 / 2 / 3），保持编号体系一致（如 1. / 1.1 / 1.1.1）。
- 关键结论、指标和责任矩阵使用表格呈现，表头加粗底纹、数值右对齐、文字左对齐。
- 正文行距 1.25~1.5 倍，段后间距 6pt；中文正文字体优先宋体/仿宋或微软雅黑，避免混用多种花哨颜色。

## 3. 生成 .docx 交付物
- 在具备 Python 环境的任务会话中，优先使用 python-docx 生成 .docx 文件：
  - 正确设置中西文字体（同时配置 w:eastAsia 与 run.font.name 防止中文回退乱码）。
  - 自动配置页眉、页脚与合理页边距（上下 2.54cm、左右 3.17cm）。
  - 生成后验证文件存在且非空，并向用户汇报输出路径与章节概览。
`,
	},
	{
		Slug:        "excel-analyst",
		DisplayName: "Excel 表格制作与数据分析",
		Description: "处理 CSV/Excel 数据清洗、多维透视统计、公式建模，并借助 openpyxl/pandas 生成带样式与公式的 .xlsx 工作簿。",
		Tags:        []string{"office", "excel", "xlsx", "data", "spreadsheet"},
		Content: `---
name: excel-analyst
description: 进行 Excel/CSV 数据清洗、统计建模、动态公式编写与多 Sheet 规范报表导出（.xlsx）。
version: 1.0.0
tags:
  - office
  - excel
  - xlsx
  - data
---

# Excel 表格制作与数据分析指南

当用户需要分析表格数据、构建财务/运营模型或生成规范 .xlsx 报表时，遵循以下流程：

## 1. 数据核验与清洗
- 先检查表头名称、数据类型、缺失值、重复行、日期格式与异常极值，再开始计算。
- 涉及金额、百分比、同比增长率等指标时，明确口径（是否含税、除零保护 IFERROR、小数精度）。

## 2. 动态公式优先原则
- **严禁写死汇总结果**：在生成的 .xlsx 中，合计、均值、占比、跨表查询必须写入原生 Excel 公式（如 SUM、SUMIFS、AVERAGE、XLOOKUP / INDEX-MATCH、IFERROR），确保用户修改原始数据后结果自动联动更新。
- 多维报表拆分为清晰的 Sheet：「汇总看板」、「明细数据」、「参数假设」。

## 3. 专业表格样式（openpyxl / pandas）
- 冻结首行表头（freeze_panes = 'A2'）并开启自动筛选（auto_filter）。
- 统一数字格式：金额 #,##0.00、整数 #,##0、百分比 0.0%、日期 yyyy-mm-dd。
- 根据内容长度自动调整列宽（中文字符按 2 倍宽度估算），表头使用深灰/深蓝底色配粗体白字，数据区加细边框与斑马纹。
- 产出后输出关键统计摘要（总行数、核心指标汇总、异常点提示）以及 .xlsx 文件路径。
`,
	},
	{
		Slug:        "pdf-toolkit",
		DisplayName: "PDF 文档解析与处理",
		Description: "提取 PDF 文本与表格、合并/拆分页面、批量汇总长文档要点，并支持通过 Python 脚本自动化处理 PDF。",
		Tags:        []string{"office", "pdf", "document", "extract"},
		Content: `---
name: pdf-toolkit
description: 提取 PDF 文本与结构化表格、执行合并拆分重排，并对长篇 PDF 报告进行精炼摘要。
version: 1.0.0
tags:
  - office
  - pdf
  - document
---

# PDF 文档解析与处理指南

当用户需要阅读长篇 PDF、提取表格数据或对 PDF 执行合并/拆分/裁剪等操作时，遵循以下流程：

## 1. 内容提取与表格还原
- 优先使用 pypdf / pdfplumber / pymupdf (fitz) 提取带页码定位的文本与表格。
- 遇到扫描件（无内嵌文本层）时，明确告知用户该文件为图像扫描型 PDF，并建议启用 OCR 工具或视觉模型逐页识别。
- 汇总长文档时保留页码引用（如 [p.12]），便于用户核对原文。

## 2. 页面加工（合并 / 拆分 / 水印 / 导出）
- 操作原始文件前绝不覆盖原文件，默认输出至新文件名（如 *_merged.pdf、*_pages_1-5.pdf）。
- 批量处理完成后汇报输出路径、页数与文件大小。
`,
	},
}

// EnsureBuiltinSkills seeds Owl's practical built-in global skills (PPT, Word, Excel, PDF)
// exactly once per data directory, with every built-in skill explicitly DISABLED (enabled = false)
// by default so users opt-in via the Skills toggle switch whenever they need them.
func (m *Manager) EnsureBuiltinSkills(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(m.dataDir) == "" {
		return nil
	}

	globalDir := m.GlobalSkillsDir()
	markerPath := filepath.Join(globalDir, builtinSeedMarkerFile)
	if _, err := os.Stat(markerPath); err == nil {
		return nil
	}
	if err := os.MkdirAll(globalDir, 0o700); err != nil {
		return err
	}

	for _, tmpl := range builtinSkillCatalog {
		skillDir := filepath.Join(globalDir, tmpl.Slug)
		skillFile := filepath.Join(skillDir, "SKILL.md")
		if _, err := os.Stat(skillFile); os.IsNotExist(err) {
			if _, err := m.SaveSkill(ctx, SaveSkillInput{
				Key:          tmpl.Slug,
				Scope:        ScopeGlobal,
				Name:         tmpl.Slug,
				Description:  tmpl.Description,
				Tags:         tmpl.Tags,
				Content:      tmpl.Content,
				SourceID:     "builtin-oss",
				SourceItemID: "builtin:skill:" + tmpl.Slug,
				Version:      "1.0.0",
			}); err != nil {
				return err
			}
		}
		// Guarantee built-in skills start OFF by default.
		if err := m.SetEnabled(ctx, tmpl.Slug, ScopeGlobal, "", false); err != nil {
			return err
		}
	}

	_ = os.WriteFile(markerPath, []byte("seeded\n"), 0o600)
	return nil
}
