using DocumentFormat.OpenXml;
using System.Globalization;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace Yibiao.OpenXmlHelper.Jobs;

sealed class FeasibilityReportMatter
{
    const string Accent = "1A5F7A";
    const string TextColor = "333333";
    const string MutedColor = "666666";

    public bool IncludeCover { get; set; }
    public bool IncludePreparationNotes { get; set; }
    public bool IncludeAppendixTables { get; set; }
    public string ProjectName { get; set; } = "";
    public string Industry { get; set; } = "";
    public string ConstructionUnit { get; set; } = "";
    public string PreparationUnit { get; set; } = "";
    public string SecurityLevel { get; set; } = "";
    public string DocumentCode { get; set; } = "";
    public string PublicationMonth { get; set; } = "";
    public string Location { get; set; } = "";
    public string ConstructionContent { get; set; } = "";
    public string ConstructionPeriodYears { get; set; } = "";
    public string OperationPeriodYears { get; set; } = "";
    public string TotalInvestment { get; set; } = "";
    public string FundingSource { get; set; } = "";

    string Title => string.IsNullOrWhiteSpace(ProjectName) ? "可行性研究报告" : ProjectName;

    public IReadOnlyList<OpenXmlElement> FrontMatter()
    {
        var center = Wp.JustificationValues.Center;
        var blocks = new List<OpenXmlElement>();
        if (IncludeCover)
        {
            blocks.AddRange([
                Paragraph(SecurityLevel, 20, "600", MutedColor, Wp.JustificationValues.Right, bold: true),
                Paragraph(Title, 40, "300", Accent, center, bold: true),
                Paragraph("可行性研究报告", 32, "600", TextColor, center, bold: true),
                Paragraph($"（所属行业：{Industry}）", 22, "2000", MutedColor, center, italic: true),
                Paragraph($"项目建设单位：{ConstructionUnit.Trim()}", 24, "180", TextColor, center, bold: true),
                Paragraph($"报告编制单位：{PreparationUnit}", 24, "180", TextColor, center),
                Paragraph($"文档识别编号：{DocumentCode.Trim()}", 22, "180", MutedColor, center),
                Paragraph($"编制出版日期：{PublicationMonth}", 22, "400", MutedColor, center),
            ]);
        }
        else
        {
            blocks.Add(Paragraph("内容由 AI 生成", 18, "120", TextColor, center, italic: true));
            blocks.Add(Paragraph(Title, 34, "300", TextColor, Wp.JustificationValues.Left, bold: true));
        }

        if (!IncludePreparationNotes) return blocks;
        blocks.AddRange([
            Paragraph("一、可行性研究报告编制说明", 28, "200", Accent, Wp.JustificationValues.Left,
                bold: true, pageBreakBefore: IncludeCover, keepNext: true),
            Paragraph($"1. 本可行性研究报告系针对“{Title}”项目进行全面技术、经济、社会与生态可行性论证而编制。",
                22, "150", TextColor, Wp.JustificationValues.Left),
            Paragraph("2. 编制依据包括国家发改委《投资项目可行性研究报告编写指南》、行业技术规范、项目单位提供的原始资料以及现场调研数据。",
                22, "300", TextColor, Wp.JustificationValues.Left),
            Paragraph("二、项目编制人员责任签发表", 28, "200", Accent, Wp.JustificationValues.Left, bold: true, keepNext: true),
            Table(["编制角色", "人员姓名", "专业职称 / 职务", "签章 / 审核状态"], [
                ["项目总负责人", "", "", ""],
                ["技术审定人", "", "", ""],
                ["主要校核人", "", "", ""],
                ["报告主编人", "", "", ""],
            ]),
        ]);
        return blocks;
    }

    public IReadOnlyList<OpenXmlElement> Appendix() => [
        Paragraph("可研报告附表汇总", 30, "300", Accent, Wp.JustificationValues.Left, bold: true, pageBreakBefore: true, keepNext: true),
        Paragraph("附表 1：项目基本情况汇总表", 24, "150", TextColor, Wp.JustificationValues.Left, bold: true, keepNext: true),
        Table(["指标名称", "数值 / 内容", "单位", "备注说明"], [
            ["项目名称", Field(ProjectName), "—", "立项全称"],
            ["建设单位", Field(ConstructionUnit), "—", "申报主体"],
            ["建设地点", Field(Location), "—", "建设区域"],
            ["建设规模", Field(ConstructionContent), "—", "产能/建设面积"],
            PeriodRow("建设工期", ConstructionPeriodYears, "施工与调试"),
            PeriodRow("运营期限", OperationPeriodYears, "运营评价期"),
            ["估算总投资", Field(TotalInvestment), "万元", "含建设投资及流动资金"],
            ["资金来源", Field(FundingSource), "—", "资本金及融资结构"],
        ]),
    ];

    static string Field(string value) => string.IsNullOrWhiteSpace(value) ? "—" : value.Trim();

    static string[] PeriodRow(string name, string value, string description) => string.IsNullOrWhiteSpace(value)
        ? [name, "—", "—", description]
        : [name, $"{value.Trim()} 年", "年", description];

    internal static Wp.Table ImageGuidance(string title, string description, int widthTwips)
    {
        var titleParagraph = Paragraph($"【插图指引】：{title}", 21, "100", Accent, Wp.JustificationValues.Left, bold: true);
        titleParagraph.InsertBefore(RestrictedHtmlDocumentRenderer.CreateRun("📸 ", "Segoe UI Emoji", 21, "000000", false, false), titleParagraph.GetFirstChild<Wp.Run>()!);
        var details = Paragraph($"规格建议：横版 16:9 / 建议居中排版 插图说明：{description}", 18, "60", "475569",
            Wp.JustificationValues.Left, italic: true);
        var cell = new Wp.TableCell(new Wp.TableCellProperties(
            new Wp.TableCellWidth { Type = Wp.TableWidthUnitValues.Pct, Width = "5000" },
            new Wp.TableCellBorders(
                new Wp.TopBorder { Val = Wp.BorderValues.Single, Size = 6, Color = "C7DCEA" },
                new Wp.LeftBorder { Val = Wp.BorderValues.Single, Size = 18, Color = Accent },
                new Wp.BottomBorder { Val = Wp.BorderValues.Single, Size = 6, Color = "C7DCEA" },
                new Wp.RightBorder { Val = Wp.BorderValues.Single, Size = 6, Color = "C7DCEA" }),
            new Wp.Shading { Val = Wp.ShadingPatternValues.Clear, Fill = "F0F6FF" },
            new Wp.TableCellMargin(
                new Wp.TopMargin { Width = "120", Type = Wp.TableWidthUnitValues.Dxa },
                new Wp.LeftMargin { Width = "200", Type = Wp.TableWidthUnitValues.Dxa },
                new Wp.BottomMargin { Width = "120", Type = Wp.TableWidthUnitValues.Dxa },
                new Wp.RightMargin { Width = "200", Type = Wp.TableWidthUnitValues.Dxa })),
            titleParagraph, details);
        return new Wp.Table(
            new Wp.TableProperties(
                new Wp.TableWidth { Type = Wp.TableWidthUnitValues.Pct, Width = "5000" },
                new Wp.TableLayout { Type = Wp.TableLayoutValues.Fixed }),
            new Wp.TableGrid(new Wp.GridColumn { Width = widthTwips.ToString(CultureInfo.InvariantCulture) }),
            new Wp.TableRow(new Wp.TableRowProperties(new Wp.CantSplit()), cell));
    }

    internal static Wp.Paragraph ImageGuidanceSpacer() => Paragraph("", 12, "150", TextColor, Wp.JustificationValues.Left);

    static Wp.Paragraph Paragraph(string text, int size, string after, string color, Wp.JustificationValues alignment,
        bool bold = false, bool italic = false, bool pageBreakBefore = false, bool keepNext = false)
    {
        var paragraph = new Wp.ParagraphProperties();
        if (keepNext) paragraph.KeepNext = new Wp.KeepNext();
        if (pageBreakBefore) paragraph.PageBreakBefore = new Wp.PageBreakBefore();
        paragraph.SpacingBetweenLines = new Wp.SpacingBetweenLines { Before = "0", After = after, Line = "240", LineRule = Wp.LineSpacingRuleValues.Auto };
        paragraph.Justification = new Wp.Justification { Val = alignment };
        paragraph.Indentation = new Wp.Indentation { FirstLine = "0" };
        return new Wp.Paragraph(paragraph, RestrictedHtmlDocumentRenderer.CreateRun(text, "宋体", size, color, bold, italic));
    }

    static Wp.Table Table(string[] header, IReadOnlyList<string[]> rows)
    {
        var table = new Wp.Table(
            new Wp.TableProperties(
                new Wp.TableWidth { Type = Wp.TableWidthUnitValues.Pct, Width = "5000" },
                new Wp.TableBorders(
                    new Wp.TopBorder { Val = Wp.BorderValues.Single, Size = 4, Color = "9AAAB3" },
                    new Wp.LeftBorder { Val = Wp.BorderValues.Single, Size = 4, Color = "9AAAB3" },
                    new Wp.BottomBorder { Val = Wp.BorderValues.Single, Size = 4, Color = "9AAAB3" },
                    new Wp.RightBorder { Val = Wp.BorderValues.Single, Size = 4, Color = "9AAAB3" },
                    new Wp.InsideHorizontalBorder { Val = Wp.BorderValues.Single, Size = 4, Color = "9AAAB3" },
                    new Wp.InsideVerticalBorder { Val = Wp.BorderValues.Single, Size = 4, Color = "9AAAB3" })),
            new Wp.TableGrid(header.Select(_ => new Wp.GridColumn { Width = "2250" })));
        table.AppendChild(Row(header, header: true));
        foreach (var values in rows) table.AppendChild(Row(values, header: false));
        return table;
    }

    static Wp.TableRow Row(string[] values, bool header)
    {
        var row = new Wp.TableRow(new Wp.TableRowProperties(new Wp.CantSplit()));
        if (header) row.TableRowProperties!.AppendChild(new Wp.TableHeader());
        foreach (var value in values)
        {
            var cell = new Wp.TableCellProperties(new Wp.TableCellWidth { Type = Wp.TableWidthUnitValues.Pct, Width = "1250" });
            if (header) cell.Shading = new Wp.Shading { Val = Wp.ShadingPatternValues.Clear, Fill = Accent };
            row.AppendChild(new Wp.TableCell(cell,
                Paragraph(value, header ? 20 : 19, "40", header ? "FFFFFF" : TextColor, Wp.JustificationValues.Center, bold: header)));
        }
        return row;
    }
}
