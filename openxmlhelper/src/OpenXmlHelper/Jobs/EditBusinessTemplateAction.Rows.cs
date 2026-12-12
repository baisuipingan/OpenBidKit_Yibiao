using DocumentFormat.OpenXml;
using MiloBid.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace MiloBid.OpenXmlHelper.Jobs;

static partial class EditBusinessTemplateAction
{
    sealed record TableRowEdit(Wp.TableRow Source, Wp.TableRow? Inserted,
        List<(Wp.TableCell Start, Wp.TableCell Continuation)> Promotions);

    static TableRowEdit RequireEditableRow(OpenXmlElement block, BusinessParagraphEdit edit)
    {
        var rows = ReadOrdinaryTableRows(block);
        if (edit.Row is not int index || index < 0 || index >= rows.Count ||
            edit.Column is not null || edit.Text != "" || edit.Expected != "" || edit.ExpectedCells is null ||
            (edit.Op == "delete_row" && edit.Cells is not null))
            throw new InvalidOperationException("增删表格行需要有效行号和该行全部原文");
        var table = (Wp.Table)block;
        NormalizeLegacyHorizontalMerges(table, rowIndex: index);
        rows = ReadOrdinaryTableRows(table);
        var row = rows[index];
        var grid = table.GetFirstChild<Wp.TableGrid>()?.Elements<Wp.GridColumn>().Count() ?? 0;
        if (index == 0 || row.Row.TableRowProperties?.GetFirstChild<Wp.TableHeader>() is not null)
            throw new InvalidOperationException("保留表头及表格的唯一一行");
        if (grid == 0 || !SpansGrid(row, grid) || row.Cells.Any(cell => cell.Cell.TableCellProperties?.HorizontalMerge is not null))
            throw new InvalidOperationException("增删行需要具有有效网格范围的静态数据行");
        var protectedRows = ProtectedRanges(rows.Select(item => (OpenXmlElement)item.Row).ToArray());
        if (protectedRows.Contains(index))
            throw new InvalidOperationException("该行处于跨行字段、书签或其他受保护范围内");
        if (row.Row.Descendants().Any(IsRowRevisionOrNumbering))
            throw new InvalidOperationException("该行包含修订或自动编号");

        var insert = edit.Op == "insert_row_after";
        if (edit.ExpectedCells.Count != row.Cells.Count || (insert &&
            (edit.Cells is null || edit.Cells.Count != row.Cells.Count || edit.Cells.Any(value => !ValidStaticText(value)))))
            throw new InvalidOperationException("请按实际单元格顺序提供原文和新增文字，纵向续格填空字符串");
        var previous = LogicalCells(rows.ElementAtOrDefault(index - 1));
        var next = rows.ElementAtOrDefault(index + 1);
        var continuingBelow = new HashSet<int>();
        foreach (var cell in LogicalCells(next))
        {
            if (!IsVerticalContinuation(cell.Cell.TableCellProperties)) continue;
            if (!row.Cells.Any(above => SameGridRange(cell, above) && above.Cell.TableCellProperties?.VerticalMerge is not null))
                throw new InvalidOperationException("下一行的纵向续格没有相同列范围的上方合并格");
            continuingBelow.Add(cell.ColumnStart);
        }

        var clone = insert ? (Wp.TableRow)row.Row.CloneNode(true) : null;
        if (clone is not null)
            WordClone.ClearParagraphIds(clone);
        var clones = clone?.Elements<Wp.TableCell>().ToArray();
        var promotions = new List<(Wp.TableCell Start, Wp.TableCell Continuation)>();
        for (var i = 0; i < row.Cells.Count; i++)
        {
            var source = row.Cells[i];
            var props = source.Cell.TableCellProperties;
            var continuation = IsVerticalContinuation(props);
            if (continuation && !previous.Any(above => SameGridRange(source, above) &&
                above.Cell.TableCellProperties?.VerticalMerge is not null))
                throw new InvalidOperationException("纵向续格没有相同列范围的上方合并格");
            var original = RowCellText(source.Cell);
            if ((continuation && original != "") || !ValidStaticText(original) || original != edit.ExpectedCells[i])
                throw new InvalidOperationException("表格行的原文与 expected_cells 不符，请读取当前表格后重试");

            var extendsBelow = continuingBelow.Contains(source.ColumnStart);
            if (clones is not null)
            {
                var cell = clones[i];
                var value = edit.Cells![i];
                if (continuation || extendsBelow)
                {
                    if (value != "")
                        throw new InvalidOperationException("新增行的纵向续格须填写空字符串");
                    cell.TableCellProperties!.VerticalMerge!.Val = Wp.MergedCellValues.Continue;
                }
                else if (cell.TableCellProperties is { } clonedProps)
                    WordStructure.RemoveChildren<Wp.VerticalMerge>(clonedProps);
                SetClonedCellText(cell, value);
            }
            else if (!continuation && extendsBelow)
            {
                NormalizeLegacyHorizontalMerges(table, column: source.ColumnStart, rowIndex: index + 1);
                var successor = LogicalCells(ReadOrdinaryTableRows(table)[index + 1])
                    .Single(cell => SameGridRange(source, cell)).Cell;
                if (protectedRows.Contains(index + 1) || successor.Descendants().Any(IsRowRevisionOrNumbering) ||
                    RowCellText(successor) != "")
                    throw new InvalidOperationException("无法在保留内容和引用的同时提升纵向合并的下一格");
                promotions.Add((source.Cell, successor));
            }
        }
        return new(row.Row, clone, promotions);
    }

    static IEnumerable<TemplateFieldScanner.TableCellInfo> LogicalCells(TemplateFieldScanner.TableRowInfo? row) =>
        row is null ? [] : LegacyHorizontalMerges.Groups(row).Select(group => group.Start with { ColumnSpan = group.ColumnSpan });

    static bool SameGridRange(TemplateFieldScanner.TableCellInfo a, TemplateFieldScanner.TableCellInfo b) =>
        a.ColumnStart == b.ColumnStart && a.ColumnSpan == b.ColumnSpan;

    static bool IsRowRevisionOrNumbering(OpenXmlElement node) =>
        node.LocalName.EndsWith("Change", StringComparison.Ordinal) ||
        node.LocalName is "ins" or "del" or "cellMerge" or "cellIns" or "cellDel" or "numPr";

    static string RowCellText(Wp.TableCell cell) =>
        string.Concat(RequireStaticCellParagraph(cell).Descendants<Wp.Text>().Select(text => text.Text));

    static void ApplyRowEdit(TableRowEdit edit)
    {
        if (edit.Inserted is { } inserted)
        {
            edit.Source.InsertAfterSelf(inserted);
            return;
        }
        // Keep the first cell's text and formatting when the remaining merge starts in the next row.
        foreach (var (start, continuation) in edit.Promotions)
        {
            continuation.InsertBeforeSelf((Wp.TableCell)start.CloneNode(true));
            WordStructure.Remove(continuation);
        }
        WordStructure.Remove(edit.Source);
    }
}
