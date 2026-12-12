using System.Globalization;
using MiloBid.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace MiloBid.OpenXmlHelper.Jobs;

static partial class EditBusinessTemplateAction
{
    sealed record OmittedColumn(Wp.DecimalNumberType Offset, int Count, Wp.TableWidthType? PreferredWidth, string? UpdatedWidth);

    static bool SpansGrid(TemplateFieldScanner.TableRowInfo row, int grid)
    {
        if (row.Cells.Count == 0 || row.Cells[0].ColumnStart < 0) return false;
        var trailing = row.Row.TableRowProperties?.GetFirstChild<Wp.GridAfter>()?.Val?.Value ?? 0;
        long end = row.Cells[0].ColumnStart;
        foreach (var cell in row.Cells)
        {
            if (cell.ColumnStart != end) return false;
            end += cell.ColumnSpan;
        }
        return trailing >= 0 && end + trailing == grid;
    }

    static OmittedColumn PrepareOmittedColumn(TemplateFieldScanner.TableRowInfo row, Wp.GridColumn[] columns,
        int column, BusinessParagraphEdit edit, bool insert)
    {
        if (edit.ExpectedCells![row.RowIndex] != "" || (insert && edit.Cells![row.RowIndex] != ""))
            throw new InvalidOperationException("目标列在该行是省略位置，原文和新增文字须为空");
        var leading = column < row.Cells[0].ColumnStart;
        var properties = row.Row.TableRowProperties!;
        Wp.DecimalNumberType offset = leading
            ? properties.GetFirstChild<Wp.GridBefore>()!
            : properties.GetFirstChild<Wp.GridAfter>()!;
        Wp.TableWidthType? width = leading
            ? properties.GetFirstChild<Wp.WidthBeforeTableRow>()
            : properties.GetFirstChild<Wp.WidthAfterTableRow>();
        var count = offset.Val!.Value + (insert ? 1 : -1);
        var updatedWidth = count > 0 ? ResizeOmittedWidth(width, columns, column, leading, offset.Val.Value, insert) : null;
        return new(offset, count, width, updatedWidth);
    }

    static string? ResizeOmittedWidth(Wp.TableWidthType? width, Wp.GridColumn[] columns,
        int column, bool leading, int count, bool insert)
    {
        var type = width?.Type?.Value;
        if (type != Wp.TableWidthUnitValues.Dxa && type != Wp.TableWidthUnitValues.Pct)
            return null;

        // Preserve the ratio of the preferred width to the grid width.
        // A percentage stays relative to the page's text extents.
        var start = leading ? 0 : columns.Length - count;
        decimal total = 0;
        decimal target = 0;
        for (var i = start; i < start + count; i++)
        {
            if (!decimal.TryParse(columns[i].Width?.Value, NumberStyles.None, CultureInfo.InvariantCulture, out var gridWidth) || gridWidth <= 0)
                throw new InvalidOperationException("无法按网格列宽更新省略位置的首选宽度");
            total += gridWidth;
            if (i == column) target = gridWidth;
        }
        var original = width!.Width?.Value ?? "";
        var percentage = original.EndsWith('%');
        var unit = percentage ? "%" : "";
        var number = percentage ? original[..^1] : original;
        if (!decimal.TryParse(number, NumberStyles.AllowDecimalPoint, CultureInfo.InvariantCulture, out var value))
            throw new InvalidOperationException("省略位置的首选宽度无效");
        var updated = value * (total + (insert ? target : -target)) / total;
        return updated.ToString(percentage ? "0.##" : "0", CultureInfo.InvariantCulture) + unit;
    }

    static void ApplyOmittedColumns(List<OmittedColumn> omitted)
    {
        foreach (var (offset, count, width, updatedWidth) in omitted)
        {
            if (count == 0)
            {
                WordStructure.Remove(offset);
                if (width is not null) WordStructure.Remove(width);
                continue;
            }
            offset.Val = count;
            if (updatedWidth is not null) width!.Width = updatedWidth;
        }
    }
}
