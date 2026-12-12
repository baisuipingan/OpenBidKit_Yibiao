using System.Globalization;
using System.Text.Json;
using System.Text.Json.Serialization;
using DocumentFormat.OpenXml;
using DocumentFormat.OpenXml.Packaging;
using MiloBid.OpenXmlHelper.BlindCheck.Fix;
using MiloBid.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace MiloBid.OpenXmlHelper.Jobs;

sealed class EditBusinessTemplateRequest
{
    public string Input { get; set; } = "";
    public string Output { get; set; } = "";
    public List<TemplateChapterRange> Chapters { get; set; } = [];
    public List<BusinessParagraphEdit> Edits { get; set; } = [];
}

[JsonUnmappedMemberHandling(JsonUnmappedMemberHandling.Disallow)]
sealed class BusinessParagraphEdit
{
    [JsonPropertyName("chapter_id")]
    public string ChapterId { get; set; } = "";
    public int? Block { get; set; }
    public string Op { get; set; } = "";
    public string Text { get; set; } = "";
    public int? Row { get; set; }
    public int? Column { get; set; }
    [JsonPropertyName("table_path")]
    public List<NestedTablePathStep?>? TablePath
    {
        get;
        set => field = value ?? throw new JsonException("内表路径不能为 null");
    }
    public string Expected { get; set; } = "";
    [JsonPropertyName("expected_cells")]
    public List<string>? ExpectedCells { get; set; }
    public List<string>? Cells { get; set; }
}

[JsonUnmappedMemberHandling(JsonUnmappedMemberHandling.Disallow)]
sealed class NestedTablePathStep
{
    public int? Row { get; set; }
    public int? Column { get; set; }
    public int? Table { get; set; }
}

static partial class EditBusinessTemplateAction
{
    public const string Name = "edit-business-template";
    public const string ResultFile = "business-template-edit.json";

    public static JobResult Execute(string workspace, string jobId)
    {
        try
        {
            var job = JobFolder.GetJobDirectory(workspace, jobId);
            var request = JsonSerializer.Deserialize<EditBusinessTemplateRequest>(
                File.ReadAllText(Path.Combine(job, JobFolder.RequestFileName)), JsonOptions.File)
                ?? throw new InvalidOperationException("商务底稿调整请求无效");
            var input = WordWorkspace.ResolveWorkspacePath(workspace, request.Input);
            var output = WordWorkspace.ResolveWorkspacePath(workspace, request.Output);
            if (WordWorkspace.PathsEqual(input, output) || request.Edits.Count is < 1 or > 50)
                return JobResult.Fail("商务底稿调整需提供独立输出路径和 1 至 50 个操作");

            WordWorkspace.CopyToWritable(input, output);
            List<FieldRowChange> fieldRows;
            using (var document = WordprocessingDocument.Open(output, true))
            {
                var part = document.MainDocumentPart ?? throw new InvalidOperationException("商务底稿缺少主文档");
                var main = part.Document ?? throw new InvalidOperationException("商务底稿缺少主文档");
                var body = main.Body ?? throw new InvalidOperationException("商务底稿缺少正文");
                var blocks = body.ChildElements.Where(node => node is not Wp.SectionProperties).ToArray();
                var chapters = ValidateChapters(request.Chapters, blocks.Length);
                var headings = TemplateLayoutReader.Read(document).Blocks
                    .Where(block => block.Heading == true && block.Index.HasValue)
                    .Select(block => block.Index!.Value).ToHashSet();
                var byBlock = ValidateOperations(request.Edits, chapters, blocks, headings, ProtectedRanges(blocks));
                var operations = byBlock.Values.SelectMany(edits => edits).ToList();
                var shiftedFields = CaptureShiftedFields(body, operations);
                foreach (var operation in operations)
                {
                    var edit = operation.Edit;
                    if (operation.Column is { } column)
                    {
                        ApplyColumnEdit(column, edit);
                        continue;
                    }
                    if (operation.Row is { } row)
                    {
                        ApplyRowEdit(row);
                        continue;
                    }
                    if (operation.CellText is { } text)
                    {
                        text.Text = edit.Text;
                        text.Space = SpaceProcessingModeValues.Preserve;
                        continue;
                    }

                    var block = edit.Block!.Value;
                    var target = (Wp.Paragraph)blocks[block];
                    if (edit.Op == "delete")
                        WordStructure.Remove(target);
                    else if (edit.Op == "insert_after")
                        target.InsertAfterSelf(CreateParagraph(target, edit.Text, headings.Contains(block)));
                    else
                        ReplaceParagraph(target, edit.Text);
                }

                var sizes = new int[blocks.Length + 1];
                for (var index = 0; index < blocks.Length; index++)
                {
                    byBlock.TryGetValue(index, out var edits);
                    sizes[index + 1] = sizes[index] + (edits?[0].Edit.Op switch { "insert_after" => 2, "delete" => 0, _ => 1 });
                }
                foreach (var chapter in request.Chapters)
                {
                    var start = sizes[chapter.StartBlock];
                    var end = sizes[chapter.EndBlock];
                    if (end <= start) throw new InvalidOperationException($"不能清空商务章节：{chapter.Title}");
                    chapter.StartBlock = start;
                    chapter.EndBlock = end;
                }
                fieldRows = VerifyShiftedFields(shiftedFields);
                main.Save();
            }

            var check = FixValidation.Compare(input, output);
            if (!check.Checked) return JobResult.Fail(check.SkippedReason);
            if (check.NewErrors.Count > 0)
                return JobResult.Fail($"商务底稿调整引入 Word 格式错误：{string.Join("；", check.NewErrors.Take(3))}");
            File.WriteAllText(Path.Combine(job, ResultFile),
                JsonSerializer.Serialize(new { chapters = request.Chapters, field_rows = fieldRows }, JsonOptions.Signal));
            return JobResult.Success(Name, ResultFile, request.Edits.Count);
        }
        catch (Exception error)
        {
            return JobResult.Fail(error.Message);
        }
    }

    static Dictionary<string, TemplateChapterRange> ValidateChapters(List<TemplateChapterRange> source, int count)
    {
        var chapters = new Dictionary<string, TemplateChapterRange>(StringComparer.Ordinal);
        var previous = 0;
        foreach (var chapter in source.OrderBy(item => item.StartBlock))
        {
            if (string.IsNullOrWhiteSpace(chapter.Id) || chapter.StartBlock < previous ||
                chapter.EndBlock <= chapter.StartBlock || chapter.EndBlock > count ||
                !chapters.TryAdd(chapter.Id, chapter))
                throw new InvalidOperationException("商务底稿章节范围无效");
            previous = chapter.EndBlock;
        }
        return chapters;
    }

    sealed record ColumnCell(TemplateFieldScanner.TableCellInfo Source, Wp.TableCell? Inserted, string? ResizedWidth);
    sealed record ColumnBookmark(Wp.BookmarkStart Bookmark, int First, int Last);
    sealed record TableColumn(Wp.GridColumn GridColumn, List<ColumnCell> Cells, List<OmittedColumn> Omitted,
        List<ColumnBookmark> Bookmarks, Wp.TableWidth? PreferredWidth, string? UpdatedWidth);
    sealed record ValidatedEdit(BusinessParagraphEdit Edit, Wp.Text? CellText = null, TableRowEdit? Row = null,
        TableColumn? Column = null);

    static SortedDictionary<int, List<ValidatedEdit>> ValidateOperations(
        List<BusinessParagraphEdit> edits, Dictionary<string, TemplateChapterRange> chapters,
        OpenXmlElement[] blocks, HashSet<int> headings, HashSet<int> protectedRanges)
    {
        var operations = new SortedDictionary<int, List<ValidatedEdit>>();
        foreach (var edit in edits)
        {
            if (!chapters.TryGetValue(edit.ChapterId, out var chapter) || chapter.RulePage == true ||
                edit.Block is not int block || block < chapter.StartBlock || block >= chapter.EndBlock ||
                edit.Op is not ("insert_after" or "replace" or "delete" or "replace_cell" or "insert_row_after" or "delete_row" or "delete_column" or "insert_column_after"))
                throw new InvalidOperationException("商务底稿调整引用了受保护或越界的正文块");
            if (protectedRanges.Contains(block))
                throw new InvalidOperationException($"商务底稿第 {block} 块包含字段、书签或其他特殊内容");
            if (edit.TablePath is not null &&
                (edit.Op is not ("replace_cell" or "insert_row_after" or "delete_row" or "delete_column" or "insert_column_after") || edit.TablePath.Count == 0))
                throw new InvalidOperationException("内表路径须为非空，且仅用于调整单元格或表格行列");
            if (!operations.TryGetValue(block, out var blockEdits))
                operations.Add(block, blockEdits = []);
            if (blockEdits.Count > 0 && (edit.Op != "replace_cell" || blockEdits[0].CellText is null))
                throw new InvalidOperationException("同一正文块的段落或表格行列操作只能单独提交");
            if (edit.Op is "insert_row_after" or "delete_row")
            {
                blockEdits.Add(new(edit, Row: RequireEditableRow(ResolveTable(blocks[block], edit.TablePath), edit)));
                continue;
            }
            if (edit.Op is "delete_column" or "insert_column_after")
            {
                blockEdits.Add(new(edit, Column: RequireEditableColumn(ResolveTable(blocks[block], edit.TablePath), edit)));
                continue;
            }
            if (edit.Op != "delete" && (string.IsNullOrWhiteSpace(edit.Text) || !ValidStaticText(edit.Text)))
                throw new InvalidOperationException("新增或替换内容应是 1 至 2000 字的单段文字");
            if (edit.Op == "replace_cell")
            {
                var cellText = RequireEditableCell(blocks[block], edit);
                if (blockEdits.Any(item => item.CellText == cellText))
                    throw new InvalidOperationException("同一单元格只能提交一次调整");
                blockEdits.Add(new(edit, cellText));
                continue;
            }
            if (edit.Row is not null || edit.Column is not null ||
                blocks[block] is not Wp.Paragraph paragraph || !IsEditable(paragraph, edit.Op == "insert_after" && headings.Contains(block)))
                throw new InvalidOperationException($"商务底稿第 {block} 块包含字段、书签或其他特殊内容");
            if (edit.Op != "insert_after" && (headings.Contains(block) || block == chapter.StartBlock && chapter.Heading is not false))
                throw new InvalidOperationException($"商务底稿第 {block} 块是章节标题");
            blockEdits.Add(new(edit));
        }
        return operations;
    }

    static List<TemplateFieldScanner.TableRowInfo> ReadOrdinaryTableRows(OpenXmlElement block)
    {
        if (block is not Wp.Table table)
            throw new InvalidOperationException("调整目标必须是商务底稿中的普通表格");
        if (table.ChildElements.Any(node => node is not (Wp.TableProperties or Wp.TableGrid or Wp.TableRow)) ||
            table.Elements<Wp.TableRow>().Any(row => row.ChildElements.Any(node => node is not (Wp.TableRowProperties or Wp.TableCell))))
            throw new InvalidOperationException("该表格包含特殊行、书签或控件，请保留原有结构");
        return TemplateFieldScanner.BuildTableRows(table);
    }

    static bool IsVerticalContinuation(Wp.TableCellProperties? props) =>
        props?.VerticalMerge is { } merge && merge.Val?.Value != Wp.MergedCellValues.Restart;

    static bool IsMergeContinuation(Wp.TableCellProperties? props) =>
        IsVerticalContinuation(props) ||
        props?.HorizontalMerge is { } merge && merge.Val?.Value != Wp.MergedCellValues.Restart;

    static bool ValidStaticText(string? text) =>
        text is not null && text.Length <= 2000 && !text.Any(char.IsControl) &&
        !text.Contains("{{YBPAGE", StringComparison.OrdinalIgnoreCase);

    static OpenXmlElement ResolveTable(OpenXmlElement block, List<NestedTablePathStep?>? tablePath)
    {
        var table = block;
        foreach (var step in tablePath ?? [])
        {
            if (step is null || step.Table is not int index || index < 0)
                throw new InvalidOperationException("内表路径需要有效的子表序号");
            var container = FindEditableCell(table, step.Row, step.Column);
            var children = container.ChildElements.Where(child => child is not Wp.TableCellProperties).ToArray();
            // Layout can flatten wrappers and text box contents into the cell's blocks.
            if (children.Any(child => child is not (Wp.Paragraph or Wp.Table) ||
                child is Wp.Paragraph paragraph && paragraph.Descendants<Wp.Table>().Any()))
                throw new InvalidOperationException("内表所在单元格含包装结构或文本框，无法确认子表位置");
            var nested = children.OfType<Wp.Table>().ElementAtOrDefault(index)
                ?? throw new InvalidOperationException("找不到内表路径指定的子表");
            if (ProtectedRanges(children).Contains(Array.IndexOf(children, nested)))
                throw new InvalidOperationException("该内表处于字段或书签范围内");
            table = nested;
        }
        return table;
    }

    static Wp.Text RequireEditableCell(OpenXmlElement block, BusinessParagraphEdit edit)
    {
        var table = ResolveTable(block, edit.TablePath);
        var text = RequireStaticCellText(FindEditableCell(table, edit.Row, edit.Column));
        if (!string.Equals(text.Text, edit.Expected, StringComparison.Ordinal))
            throw new InvalidOperationException("单元格内容与 expected 不符，请读取当前表格后重试");
        if (text.Text.Contains("{{YBPAGE", StringComparison.OrdinalIgnoreCase))
            throw new InvalidOperationException("不能修改包含页码引用的单元格");
        return text;
    }

    static Wp.TableCell FindEditableCell(OpenXmlElement table, int? row, int? gridColumn)
    {
        if (row is not int rowIndex || rowIndex < 0 || gridColumn is not int column || column < 0)
            throw new InvalidOperationException("单元格调整需要有效的行和网格列");
        var rows = ReadOrdinaryTableRows(table);
        var cell = rows.ElementAtOrDefault(rowIndex)?.Cells.SingleOrDefault(cell => cell.ColumnStart == column);
        if (cell is null)
            throw new InvalidOperationException("找不到网格列起点对应的实际单元格");
        if (IsMergeContinuation(cell.Cell.TableCellProperties))
            throw new InvalidOperationException("请在合并区域的起始单元格调整文字");

        var cells = rows.SelectMany(row => row.Cells).Select(item => (OpenXmlElement)item.Cell).ToArray();
        if (ProtectedRanges(cells).Contains(Array.IndexOf(cells, cell.Cell)))
            throw new InvalidOperationException("该单元格处于字段或书签范围内");
        return cell.Cell;
    }

    static TableColumn RequireEditableColumn(OpenXmlElement block, BusinessParagraphEdit edit)
    {
        var insert = edit.Op == "insert_column_after";
        if (edit.Column is not int column || column < 0 || edit.ExpectedCells is null ||
            edit.Row is not null || edit.Text != "" || edit.Expected != "" || (!insert && edit.Cells is not null))
            throw new InvalidOperationException("调整表格列需要有效网格列号和该列各行原文");
        if (block is not Wp.Table table)
            throw new InvalidOperationException("调整目标必须是商务底稿中的普通表格");
        var grid = table.GetFirstChild<Wp.TableGrid>();
        var columns = grid?.Elements<Wp.GridColumn>().ToArray() ?? [];
        if (column >= columns.Length || (!insert && columns.Length < 2))
            throw new InvalidOperationException("需要有效网格列号。删除后须至少保留一列");
        if (table.Descendants().Any(node => node.Ancestors<Wp.Table>().FirstOrDefault() == table && IsGridRevision(node)))
            throw new InvalidOperationException("该表格网格包含结构修订");
        NormalizeLegacyHorizontalMerges(table, column);
        var rows = ReadOrdinaryTableRows(table);
        if (rows.Count == 0 || rows.Any(row => !SpansGrid(row, columns.Length)))
            throw new InvalidOperationException("表格行的单元格及省略列须与逻辑网格对齐");
        if (insert && (edit.Cells is null || edit.Cells.Count != rows.Count || edit.Cells.Any(text => !ValidStaticText(text))))
            throw new InvalidOperationException("cells 必须按表格行顺序提供每个新单元格的单段文字");

        var (cells, omitted) = PrepareColumnCells(rows, columns, column, edit, insert);
        var bookmarks = PrepareColumnBookmarks(table, columns.Length, column, insert);

        var preferredWidth = table.GetFirstChild<Wp.TableProperties>()?.GetFirstChild<Wp.TableWidth>();
        if (preferredWidth?.Type?.Value != Wp.TableWidthUnitValues.Dxa)
            return new(columns[column], cells, omitted, bookmarks, null, null);
        return new(columns[column], cells, omitted, bookmarks, preferredWidth, ResizeWidth(preferredWidth.Width, columns[column], insert));
    }

    static bool IsGridRevision(OpenXmlElement node) => node.LocalName is "tblPrChange" or "tblGridChange" or "trPrChange" or
        "tcPrChange" or "cellMerge" or "cellIns" or "cellDel" ||
        node.Parent is Wp.TableRowProperties && node.LocalName is ("ins" or "del");

    static (List<ColumnCell> Cells, List<OmittedColumn> Omitted) PrepareColumnCells(
        List<TemplateFieldScanner.TableRowInfo> rows, Wp.GridColumn[] columns, int column, BusinessParagraphEdit edit, bool insert)
    {
        if (edit.ExpectedCells!.Count != rows.Count)
            throw new InvalidOperationException("expected_cells 必须为该列按行提供原文");
        var allCells = rows.SelectMany(row => row.Cells).Select(cell => (OpenXmlElement)cell.Cell).ToArray();
        var protectedCells = ProtectedRanges(allCells);
        var cellIndexes = allCells.Select((cell, index) => (cell, index)).ToDictionary(item => item.cell, item => item.index);
        var prepared = new List<ColumnCell>(rows.Count);
        var omitted = new List<OmittedColumn>();
        var gridColumn = columns[column];
        TemplateFieldScanner.TableCellInfo? previous = null;
        foreach (var row in rows)
        {
            var source = row.Cells.SingleOrDefault(cell => cell.ColumnStart <= column && cell.ColumnStart + cell.ColumnSpan > column);
            if (source is null)
            {
                omitted.Add(PrepareOmittedColumn(row, columns, column, edit, insert));
                previous = null;
                continue;
            }
            var props = source.Cell.TableCellProperties;
            if (props?.HorizontalMerge is not null)
                throw new InvalidOperationException("调整目标列经过旧式横向合并，无法确认合并边界");
            var continues = IsVerticalContinuation(props);
            if (continues)
            {
                if (previous?.Cell.TableCellProperties?.VerticalMerge is null ||
                    previous.ColumnStart != source.ColumnStart || previous.ColumnSpan != source.ColumnSpan)
                    throw new InvalidOperationException("调整目标列的纵向合并没有相同列范围的起始格");
            }
            previous = source;
            var resize = insert ? column + 1 < source.ColumnStart + source.ColumnSpan : source.ColumnSpan > 1;
            // The layout omits merge continuations, but edits must retain one entry per physical row.
            var expected = edit.ExpectedCells[row.RowIndex];
            var original = continues ? "" : string.Concat(source.Cell.Descendants<Wp.Text>().Select(item => item.Text));
            if (!string.Equals(original, expected, StringComparison.Ordinal))
                throw new InvalidOperationException("表格列的原文与 expected_cells 不符，请读取当前表格后重试");
            if (resize)
            {
                if (insert && edit.Cells![row.RowIndex] != "")
                    throw new InvalidOperationException("新列落在横向合并格内，该行新增文字须为空");
                var width = props?.TableCellWidth;
                prepared.Add(new(source, null, width?.Type?.Value == Wp.TableWidthUnitValues.Dxa
                    ? ResizeWidth(width.Width, gridColumn, insert) : null));
                continue;
            }
            if (protectedCells.Contains(cellIndexes[source.Cell]))
                throw new InvalidOperationException("目标列单元格处于字段或书签范围内");
            RequireStaticCellParagraph(source.Cell);
            if (source.Cell.Descendants().Any(node => node.LocalName is "numPr" or "pPrChange" or "rPrChange") ||
                !ValidStaticText(original))
                throw new InvalidOperationException("目标列含修订、编号或页码引用");
            if (!insert)
            {
                if (row.Cells.Count == 1)
                    throw new InvalidOperationException("不能删除表格行的唯一单元格");
                if (continues && source.Cell.Descendants<Wp.Text>().Any(text => !string.IsNullOrEmpty(text.Text)))
                    throw new InvalidOperationException("纵向合并的续格含有原文");
                prepared.Add(new(source, null, null));
                continue;
            }
            var cell = (Wp.TableCell)source.Cell.CloneNode(true);
            WordClone.ClearParagraphIds(cell);
            if (cell.TableCellProperties is { } clonedProps)
            {
                WordStructure.RemoveChildren<Wp.GridSpan>(clonedProps);
                WordStructure.RemoveChildren<Wp.VerticalMerge>(clonedProps);
                if (source.ColumnSpan > 1 && clonedProps.TableCellWidth is { } widthProperty)
                {
                    // The new cell occupies one grid column even when its sample spans multiple columns.
                    widthProperty.Type = Wp.TableWidthUnitValues.Dxa;
                    widthProperty.Width = gridColumn.Width?.Value ?? "0";
                }
            }
            SetClonedCellText(cell, edit.Cells![row.RowIndex]);
            prepared.Add(new(source, cell, null));
        }
        return (prepared, omitted);
    }

    static List<ColumnBookmark> PrepareColumnBookmarks(Wp.Table table, int grid, int column, bool insert)
    {
        var bookmarks = new List<ColumnBookmark>();
        var ends = table.Descendants<Wp.BookmarkEnd>().Where(end => end.Ancestors<Wp.Table>().FirstOrDefault() == table)
            .ToLookup(end => end.Id?.Value, StringComparer.Ordinal);
        foreach (var start in table.Descendants<Wp.BookmarkStart>().Where(start =>
            start.Ancestors<Wp.Table>().FirstOrDefault() == table && (start.ColumnFirst is not null || start.ColumnLast is not null)))
        {
            if (start.ColumnFirst?.Value is not int first || start.ColumnLast?.Value is not int last ||
                first < 0 || last < first || last >= grid ||
                string.IsNullOrEmpty(start.Id?.Value) || ends[start.Id.Value].ToArray() is not [var end] || !start.IsBefore(end))
                throw new InvalidOperationException("表格书签的起止列或结束位置无效");
            if (!insert && first == last && first == column)
                throw new InvalidOperationException("不能删除表格书签所引用的唯一一列");
            var firstAfter = insert ? first + (column < first ? 1 : 0) : first - (column < first ? 1 : 0);
            var lastAfter = insert ? last + (column < last ? 1 : 0) : last - (column <= last ? 1 : 0);
            if (firstAfter != first || lastAfter != last)
                bookmarks.Add(new(start, firstAfter, lastAfter));
        }
        return bookmarks;
    }

    static string ResizeWidth(StringValue? original, Wp.GridColumn gridColumn, bool insert)
    {
        if (!long.TryParse(original?.Value, NumberStyles.None, CultureInfo.InvariantCulture, out var width) ||
            !long.TryParse(gridColumn.Width?.Value, NumberStyles.None, CultureInfo.InvariantCulture, out var columnWidth) ||
            columnWidth <= 0 || (insert ? width <= 0 || width > long.MaxValue - columnWidth : width <= columnWidth))
            throw new InvalidOperationException("无法在列调整后保留有效宽度");
        return (insert ? width + columnWidth : width - columnWidth).ToString(CultureInfo.InvariantCulture);
    }

    static void ApplyColumnEdit(TableColumn column, BusinessParagraphEdit edit)
    {
        var insert = edit.Op == "insert_column_after";
        if (insert)
            column.GridColumn.InsertAfterSelf((Wp.GridColumn)column.GridColumn.CloneNode(true));
        else
            WordStructure.RemoveRange(column.Cells.Where(cell => cell.Source.ColumnSpan == 1)
                .Select(cell => (OpenXmlElement)cell.Source.Cell).Prepend(column.GridColumn));
        foreach (var (source, inserted, resizedWidth) in column.Cells)
        {
            if (inserted is not null)
            {
                source.Cell.InsertAfterSelf(inserted);
                continue;
            }
            if (!insert && source.ColumnSpan == 1)
                continue;
            var props = source.Cell.TableCellProperties!;
            var span = source.ColumnSpan + (insert ? 1 : -1);
            if (span == 1)
                WordStructure.RemoveChildren<Wp.GridSpan>(props);
            else
                props.GridSpan!.Val = span;
            if (resizedWidth is not null)
                props.TableCellWidth!.Width = resizedWidth;
        }
        foreach (var (bookmark, first, last) in column.Bookmarks)
        {
            bookmark.ColumnFirst = first;
            bookmark.ColumnLast = last;
        }
        ApplyOmittedColumns(column.Omitted);
        if (column.PreferredWidth is { } preferredWidth)
            preferredWidth.Width = column.UpdatedWidth;
    }

    static void SetClonedCellText(Wp.TableCell cell, string value)
    {
        var paragraph = cell.Elements<Wp.Paragraph>().Single();
        var texts = paragraph.Descendants<Wp.Text>().ToArray();
        var text = texts.FirstOrDefault();
        if (text is null)
        {
            if (value.Length == 0) return;
            var run = paragraph.Elements<Wp.Run>().FirstOrDefault() ?? paragraph.AppendChild(new Wp.Run());
            text = run.AppendChild(new Wp.Text());
        }
        text.Text = value;
        text.Space = SpaceProcessingModeValues.Preserve;
        foreach (var remaining in texts.Skip(1))
            remaining.Text = "";
    }

    sealed record ShiftedField(string Id, Wp.SdtRun Control, Wp.TableCell Cell, Wp.TableRow Row, int From, int To);
    sealed record TableRowShift(Wp.Table Table, List<ShiftedField> Fields);
    sealed record FieldRowChange(string Id, int From, int To);

    static List<TableRowShift> CaptureShiftedFields(Wp.Body body, IEnumerable<ValidatedEdit> operations)
    {
        var shifts = new List<TableRowShift>();
        foreach (var operation in operations)
        {
            if (operation.Row?.Source.Parent is not Wp.Table table || operation.Edit.Row is not int rowIndex) continue;
            var fields = new List<ShiftedField>();
            var delta = operation.Edit.Op == "delete_row" ? -1 : 1;
            foreach (var row in TemplateFieldScanner.BuildTableRows(table).Skip(rowIndex + 1))
            {
                foreach (var cell in row.Cells)
                {
                    foreach (var control in cell.Cell.Descendants<Wp.SdtElement>())
                    {
                        var id = TemplateLayoutReader.FieldIdOf(control);
                        if (control is not Wp.SdtRun run || string.IsNullOrEmpty(id) || IsMergeContinuation(cell.Cell.TableCellProperties) ||
                            run.Parent is not Wp.Paragraph paragraph || paragraph.Parent != cell.Cell)
                            throw new InvalidOperationException("后续行的表单控件位于嵌套位置或合并续格，无法安全更新行号");
                        var from = row.RowIndex + 1;
                        fields.Add(new(id, run, cell.Cell, row.Row, from, from + delta));
                    }
                }
            }
            if (fields.Count > 0) shifts.Add(new(table, fields));
        }

        if (shifts.Count > 0)
        {
            var fieldCounts = body.Descendants<Wp.SdtElement>()
                .Select(TemplateLayoutReader.FieldIdOf).OfType<string>()
                .GroupBy(id => id, StringComparer.Ordinal).ToDictionary(group => group.Key, group => group.Count(), StringComparer.Ordinal);
            if (shifts.SelectMany(shift => shift.Fields).Any(field => fieldCounts[field.Id] != 1))
                throw new InvalidOperationException("后续行的表单字段编号重复，无法安全更新行号");
        }
        return shifts;
    }

    static List<FieldRowChange> VerifyShiftedFields(List<TableRowShift> shifts)
    {
        var changes = new List<FieldRowChange>();
        foreach (var (table, fields) in shifts)
        {
            var rows = TemplateFieldScanner.BuildTableRows(table);
            foreach (var field in fields)
            {
                var row = rows.ElementAtOrDefault(field.To - 1);
                if (row is null || row.Row != field.Row || field.Cell.Parent != field.Row ||
                    field.Control.Parent?.Parent != field.Cell || TemplateLayoutReader.FieldIdOf(field.Control) != field.Id)
                    throw new InvalidOperationException("表单字段在候选商务底稿中的位置与预期不符");
                changes.Add(new(field.Id, field.From, field.To));
            }
        }
        return changes;
    }

    static Wp.Paragraph RequireStaticCellParagraph(Wp.TableCell cell)
    {
        if (cell.ChildElements.Any(node => node is not (Wp.TableCellProperties or Wp.Paragraph)) ||
            cell.Elements<Wp.Paragraph>().ToArray() is not [var paragraph] || !IsEditable(paragraph, false))
            throw new InvalidOperationException("单元格必须是单个静态文字段落，不能包含字段或其他内容");
        return paragraph;
    }

    static Wp.Paragraph RequirePlainCellParagraph(Wp.TableCell cell)
    {
        var paragraph = RequireStaticCellParagraph(cell);
        if (paragraph.Descendants<Wp.Text>().Skip(1).Any())
            throw new InvalidOperationException("单元格必须是单个静态文字片段，不能包含字段或其他内容");
        return paragraph;
    }

    static Wp.Text RequireStaticCellText(Wp.TableCell cell) =>
        RequirePlainCellParagraph(cell).Descendants<Wp.Text>().SingleOrDefault()
            ?? throw new InvalidOperationException("单元格必须包含一个静态文字片段");

    static HashSet<int> ProtectedRanges(OpenXmlElement[] blocks)
    {
        var protectedBlocks = new HashSet<int>();
        var active = new HashSet<(string Kind, string Id)>();
        var marks = new HashSet<string>(StringComparer.Ordinal)
        {
            "bookmark", "commentRange", "perm", "moveFromRange", "moveToRange",
            "customXmlInsRange", "customXmlDelRange", "customXmlMoveFromRange", "customXmlMoveToRange"
        };
        var fieldDepth = 0;
        for (var index = 0; index < blocks.Length; index++)
        {
            if (active.Count > 0 || fieldDepth > 0) protectedBlocks.Add(index);
            foreach (var node in blocks[index].Descendants())
            {
                if (node is Wp.FieldChar field)
                {
                    if (field.FieldCharType?.Value == Wp.FieldCharValues.Begin) fieldDepth++;
                    if (field.FieldCharType?.Value == Wp.FieldCharValues.End && fieldDepth > 0) fieldDepth--;
                }
                if (node.NamespaceUri != blocks[index].NamespaceUri) continue;
                var start = node.LocalName.EndsWith("Start", StringComparison.Ordinal);
                if (!start && !node.LocalName.EndsWith("End", StringComparison.Ordinal)) continue;
                var kind = node.LocalName[..(start ? ^5 : ^3)];
                if (!marks.Contains(kind)) continue;
                var id = node.GetAttributes().FirstOrDefault(attr => attr.LocalName == "id").Value;
                if (string.IsNullOrEmpty(id)) continue;
                if (start) active.Add((kind, id));
                else active.Remove((kind, id));
            }
            if (active.Count > 0 || fieldDepth > 0) protectedBlocks.Add(index);
        }
        return protectedBlocks;
    }

    static bool IsEditable(Wp.Paragraph paragraph, bool insert)
    {
        if (paragraph.ParagraphProperties?.GetFirstChild<Wp.SectionProperties>() is not null)
            return false;
        foreach (var node in paragraph.ChildElements)
        {
            if (node is Wp.ParagraphProperties || (insert && node is (Wp.BookmarkStart or Wp.BookmarkEnd)))
                continue;
            if (node is not Wp.Run run || run.ChildElements.Any(item => item is not (Wp.RunProperties or Wp.Text)))
                return false;
        }
        return true;
    }

    static Wp.Paragraph CreateParagraph(Wp.Paragraph anchor, string value, bool isHeading)
    {
        var paragraph = new Wp.Paragraph();
        var style = anchor.ParagraphProperties?.ParagraphStyleId;
        if (!isHeading && style?.Val?.Value is { } id)
            paragraph.Append(new Wp.ParagraphProperties(new Wp.ParagraphStyleId { Val = id }));
        paragraph.Append(new Wp.Run(new Wp.Text(value) { Space = SpaceProcessingModeValues.Preserve }));
        return paragraph;
    }

    static void ReplaceParagraph(Wp.Paragraph paragraph, string value)
    {
        var first = paragraph.Elements<Wp.Run>().FirstOrDefault();
        var format = first?.RunProperties?.CloneNode(true);
        WordStructure.RemoveChildren<Wp.Run>(paragraph);
        var run = new Wp.Run();
        if (format is not null) run.Append(format);
        run.Append(new Wp.Text(value) { Space = SpaceProcessingModeValues.Preserve });
        paragraph.Append(run);
    }
}
