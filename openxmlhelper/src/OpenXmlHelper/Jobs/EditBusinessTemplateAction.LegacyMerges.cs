using System.Globalization;
using DocumentFormat.OpenXml;
using MiloBid.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace MiloBid.OpenXmlHelper.Jobs;

static partial class EditBusinessTemplateAction
{
    static void NormalizeLegacyHorizontalMerges(Wp.Table table, int? column = null, int? rowIndex = null)
    {
        var groups = TemplateFieldScanner.BuildTableRows(table)
            .Where(row => rowIndex is null || row.RowIndex == rowIndex)
            .SelectMany(LegacyHorizontalMerges.Groups)
            .Where(group => group.Start.Cell.TableCellProperties?.HorizontalMerge is not null &&
                (column is null || group.Start.ColumnStart <= column && column < group.Start.ColumnStart + group.ColumnSpan))
            .ToArray();
        if (groups.Length == 0) return;
        if (table.Descendants().Any(node => node.Ancestors<Wp.Table>().FirstOrDefault() == table && IsGridRevision(node)))
            throw new InvalidOperationException("该表格网格包含结构修订");

        foreach (var group in groups)
        {
            var properties = group.Start.Cell.TableCellProperties!;
            if (LegacyHorizontalMerges.IsContinuation(group.Start.Cell))
                throw new InvalidOperationException("旧式横向合并续格没有对应的起始格");
            if (group.Continuations.Count > 0)
                CollapseLegacyHorizontalMerge(group, properties);
            WordStructure.RemoveChildren<Wp.HorizontalMerge>(properties);
        }
    }

    static void CollapseLegacyHorizontalMerge(LegacyHorizontalMerges.Group group, Wp.TableCellProperties properties)
    {
        var content = group.Continuations.SelectMany(LegacyHorizontalMerges.VisibleContinuationContent).ToArray();
        if (content.Any(child => child is not Wp.Paragraph paragraph || !IsEditable(paragraph, false) ||
            paragraph.Descendants().Any(node => node.LocalName is "numPr" or "pPrChange" or "rPrChange")))
            throw new InvalidOperationException("旧式横向合并续格含有书签、表单控件、域或其他受保护内容");

        foreach (var cell in group.Continuations)
        {
            if (cell.TableCellProperties?.VerticalMerge is not null &&
                (properties.VerticalMerge is null || IsVerticalContinuation(properties) != IsVerticalContinuation(cell.TableCellProperties)))
                throw new InvalidOperationException("旧式横向合并中的纵向合并状态不一致");
        }

        WordStructure.SetSingleChild(properties, new Wp.GridSpan { Val = group.ColumnSpan });
        MergeLegacyWidths(properties, group.Continuations);
        var finalBorders = group.Continuations[^1].TableCellProperties?.TableCellBorders;
        if (properties.TableCellBorders is { } firstBorders)
        {
            WordStructure.RemoveChildren<Wp.RightBorder>(firstBorders);
            WordStructure.RemoveChildren<Wp.EndBorder>(firstBorders);
        }
        if (finalBorders?.RightBorder is not null || finalBorders?.EndBorder is not null)
        {
            var borders = properties.TableCellBorders ??
                WordStructure.SetSingleChild(properties, new Wp.TableCellBorders());
            if (finalBorders.RightBorder is { } right)
                WordStructure.SetSingleChild(borders, (Wp.RightBorder)right.CloneNode(true));
            if (finalBorders.EndBorder is { } end)
                WordStructure.SetSingleChild(borders, (Wp.EndBorder)end.CloneNode(true));
        }

        foreach (var child in content)
            WordStructure.AppendTo(child, group.Start.Cell);
        WordStructure.RemoveRange(group.Continuations);
    }

    static void MergeLegacyWidths(Wp.TableCellProperties properties, IReadOnlyList<Wp.TableCell> continuations)
    {
        var widths = continuations.Select(cell => cell.TableCellProperties?.TableCellWidth)
            .Prepend(properties.TableCellWidth).ToArray();
        if (widths.All(width => width is null)) return;
        var type = widths[0]?.Type?.Value;
        if (type == Wp.TableWidthUnitValues.Auto && widths.All(width => width?.Type?.Value == type)) return;
        if (type == Wp.TableWidthUnitValues.Dxa || type == Wp.TableWidthUnitValues.Pct)
        {
            var measurements = new List<long>(widths.Length);
            foreach (var width in widths)
            {
                if (width?.Type?.Value != type ||
                    !long.TryParse(width.Width?.Value, NumberStyles.None, CultureInfo.InvariantCulture, out var measurement) ||
                    measurement < 0 || measurement > int.MaxValue)
                    break;
                measurements.Add(measurement);
            }
            if (measurements.Count == widths.Length)
            {
                var total = measurements.Sum();
                if (total > 0 && total <= int.MaxValue)
                {
                    properties.TableCellWidth!.Width = total.ToString(CultureInfo.InvariantCulture);
                    return;
                }
            }
        }

        // Resolve mixed or absent preferred widths from the existing table grid.
        WordStructure.RemoveChildren<Wp.TableCellWidth>(properties);
    }
}

static class LegacyHorizontalMerges
{
    internal sealed record Group(TemplateFieldScanner.TableCellInfo Start, int ColumnSpan, IReadOnlyList<Wp.TableCell> Continuations);

    internal static IEnumerable<Group> Groups(TemplateFieldScanner.TableRowInfo row)
    {
        for (var index = 0; index < row.Cells.Count; index++)
        {
            var start = row.Cells[index];
            var span = start.ColumnSpan;
            List<Wp.TableCell>? continuations = null;
            if (start.Cell.TableCellProperties?.HorizontalMerge?.Val?.Value == Wp.MergedCellValues.Restart)
            {
                while (index + 1 < row.Cells.Count && IsContinuation(row.Cells[index + 1].Cell))
                {
                    var continued = row.Cells[++index];
                    continuations ??= [];
                    continuations.Add(continued.Cell);
                    span = checked(span + continued.ColumnSpan);
                }
            }
            yield return new(start, span, continuations ?? []);
        }
    }

    internal static bool IsContinuation(Wp.TableCell cell) =>
        cell.TableCellProperties?.HorizontalMerge is { } merge && merge.Val?.Value != Wp.MergedCellValues.Restart;

    internal static IEnumerable<OpenXmlElement> VisibleContinuationContent(Wp.TableCell cell)
    {
        var content = cell.ChildElements.Where(child => child is not Wp.TableCellProperties).ToArray();
        // An empty continuation normally has one mandatory paragraph.
        if (content is [Wp.Paragraph paragraph] && paragraph.ChildElements.All(child =>
            child is Wp.ParagraphProperties props && props.ChildElements.All(item => item is Wp.ParagraphStyleId or Wp.Justification) ||
            child is Wp.Run run && run.ChildElements.All(item => item is Wp.RunProperties || item is Wp.Text { Text.Length: 0 })))
            return [];
        return content;
    }
}
