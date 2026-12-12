using System.Text.RegularExpressions;
using DocumentFormat.OpenXml;
using MiloBid.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace MiloBid.OpenXmlHelper.Jobs;

/// <summary>
/// 整本导出删除清单表未使用的行（未使用由 Main 按确认弹窗的空行规则判定）。
/// 只删整行字段都在列表中、字段以外只有序号类文字、且没有合并单元格或子表格的行。
/// </summary>
static class ListRowRemover
{
    // 字段以外允许的文字：预印的序号、标点和空白。
    static readonly Regex SerialOnly = new(@"^[\s\d\p{P}]*$", RegexOptions.CultureInvariant | RegexOptions.Compiled);

    public static int Remove(OpenXmlElement container, IReadOnlyCollection<string> fieldIds)
    {
        if (fieldIds.Count == 0) return 0;
        var ids = fieldIds.ToHashSet(StringComparer.Ordinal);
        var rows = container.Descendants<Wp.SdtElement>()
            .Where(control => !control.Ancestors<AlternateContentFallback>().Any()
                && TemplateLayoutReader.FieldIdOf(control) is { } id && ids.Contains(id))
            .Select(control => control.Ancestors<Wp.TableRow>().FirstOrDefault())
            .OfType<Wp.TableRow>()
            .Where(row => row.Parent is not null)
            .Distinct()
            .ToList();
        var removed = 0;
        foreach (var row in rows)
        {
            // 外层承载行是子表格布局的一部分，只在子表格内清理未使用的行。
            if (row.Descendants().Any(node => node is Wp.Table or Wp.Drawing or Wp.FieldChar or Wp.SimpleField)
                || row.Elements<Wp.TableCell>().Any(HasMergedCell)) continue;
            if (row.Descendants<Wp.SdtElement>().Any(control =>
                TemplateLayoutReader.FieldIdOf(control) is { } id && !ids.Contains(id))) continue;
            // Keep the same top-level table block when chapter ranges still refer to it.
            if (row.Ancestors<Wp.Table>().FirstOrDefault() is not { } table
                || !table.Descendants<Wp.TableRow>().Any(other => !ReferenceEquals(other, row)
                    && ReferenceEquals(other.Ancestors<Wp.Table>().FirstOrDefault(), table))) continue;
            var outside = string.Concat(row.Descendants<Wp.Text>()
                .Where(text => !text.Ancestors<Wp.SdtElement>().Any(control =>
                    TemplateLayoutReader.FieldIdOf(control) is not null && control.Ancestors<Wp.TableRow>().FirstOrDefault() == row))
                .Select(text => text.Text));
            if (!SerialOnly.IsMatch(outside)) continue;
            WordStructure.Remove(row);
            removed += 1;
        }
        return removed;
    }

    static bool HasMergedCell(Wp.TableCell cell) => cell.TableCellProperties is { } properties &&
        (properties.GridSpan?.Val?.Value > 1 || properties.HorizontalMerge is not null || properties.VerticalMerge is not null);
}
