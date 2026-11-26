using System.Text.RegularExpressions;
using Yibiao.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace Yibiao.OpenXmlHelper.Jobs;

/// <summary>
/// 整本导出删除清单表未使用的行（未使用由 Main 按确认弹窗的空行规则判定）。
/// 只删整行字段都在列表中、字段以外只有序号类文字、且没有合并单元格或子表格的行。
/// </summary>
static class ListRowRemover
{
    // 字段以外允许的文字：预印的序号、标点和空白。
    static readonly Regex SerialOnly = new(@"^[\s\d\p{P}]*$", RegexOptions.CultureInvariant | RegexOptions.Compiled);

    public static int Remove(IReadOnlyDictionary<string, List<Wp.SdtElement>> controls, IReadOnlyCollection<string> fieldIds)
    {
        var ids = fieldIds.ToHashSet(StringComparer.Ordinal);
        var rows = ids
            .Where(controls.ContainsKey)
            .SelectMany(id => controls[id])
            .Select(control => control.Ancestors<Wp.TableRow>().FirstOrDefault())
            .OfType<Wp.TableRow>()
            .Where(row => row.Parent is not null)
            .Distinct()
            .ToList();
        var removed = 0;
        foreach (var row in rows)
        {
            // 外层承载行是子表格布局的一部分，只在子表格内清理未使用的行。
            if (row.Descendants<Wp.Table>().Any() || row.Elements<Wp.TableCell>().Any(HasMergedCell)) continue;
            var fields = row.Descendants<Wp.SdtElement>().Where(control => FieldId(control) is not null).ToList();
            if (fields.Any(control => !ids.Contains(FieldId(control)!))) continue;
            // Keep the same top-level table block when chapter ranges still refer to it.
            if (row.Ancestors<Wp.Table>().FirstOrDefault() is not { } table
                || !table.Descendants<Wp.TableRow>().Any(other => !ReferenceEquals(other, row)
                    && ReferenceEquals(other.Ancestors<Wp.Table>().FirstOrDefault(), table))) continue;
            var outside = string.Concat(row.Descendants<Wp.Text>()
                .Where(text => !text.Ancestors<Wp.SdtElement>().Any(control => FieldId(control) is not null))
                .Select(text => text.Text));
            if (!SerialOnly.IsMatch(outside)) continue;
            WordStructure.Remove(row);
            removed += 1;
        }
        return removed;
    }

    static bool HasMergedCell(Wp.TableCell cell) => cell.TableCellProperties is { } properties &&
        (properties.GridSpan?.Val?.Value > 1 || properties.HorizontalMerge is not null || properties.VerticalMerge is not null);

    static string? FieldId(Wp.SdtElement control)
    {
        var tag = control.GetFirstChild<Wp.SdtProperties>()?.GetFirstChild<Wp.Tag>()?.Val?.Value ?? "";
        return tag.StartsWith(TemplateFieldSdtWriter.TagPrefix, StringComparison.Ordinal) ? tag[TemplateFieldSdtWriter.TagPrefix.Length..] : null;
    }
}
