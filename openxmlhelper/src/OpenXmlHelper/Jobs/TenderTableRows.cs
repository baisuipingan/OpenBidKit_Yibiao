using DocumentFormat.OpenXml;
using MiloBid.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace MiloBid.OpenXmlHelper.Jobs;

static class TenderTableRows
{
    static List<(OpenXmlElement Container, Wp.TableRow Row)> ReadRows(Wp.Table table)
    {
        var rows = new List<(OpenXmlElement, Wp.TableRow)>();
        foreach (var element in table.ChildElements)
        {
            IEnumerable<Wp.TableRow> contained = element switch
            {
                Wp.TableRow direct => [direct],
                Wp.SdtRow control => control.SdtContentRow?.Elements<Wp.TableRow>() ?? [],
                Wp.CustomXmlRow custom => custom.Elements<Wp.TableRow>(),
                _ => [],
            };
            rows.AddRange(contained.Select(row => (element, row)));
        }
        return rows;
    }

    // Row positions refer to the physical rows of the original top-level table.
    public static Dictionary<(string Path, int Block), HashSet<int>> Resolve(
        Dictionary<string, SourceDocument> session,
        Dictionary<string, Dictionary<int, List<int>>>? requested)
    {
        var result = new Dictionary<(string Path, int Block), HashSet<int>>();
        foreach (var (path, tables) in requested ?? [])
        {
            var source = session.Values.FirstOrDefault(item => string.Equals(item.RelativePath, path, StringComparison.OrdinalIgnoreCase))
                ?? throw new InvalidOperationException("标段的 Word 表格来源无效");
            foreach (var (index, rows) in tables)
            {
                if (index < 0 || index >= source.Blocks.Count || source.Blocks[index].Element is not Wp.Table table)
                    throw new InvalidOperationException("标段的 Word 表格位置无效");
                var rowCount = ReadRows(table).Count;
                var removed = rows.ToHashSet();
                if (removed.Count >= rowCount || removed.Any(row => row < 0 || row >= rowCount))
                    throw new InvalidOperationException("标段的 Word 表格行范围无效");
                result.Add((source.Path, index), removed);
            }
        }
        return result;
    }

    public static string PreviewText(BlockInfo block, Dictionary<(string Path, int Block), HashSet<int>> removed)
    {
        if (!removed.TryGetValue((block.SourcePath, block.BlockIndex), out var rows) || block.Element is not Wp.Table table)
            return block.Text;
        return WordWorkspace.Normalize(string.Join(" ", ReadRows(table)
            .Where((_, index) => !rows.Contains(index)).Select(item => item.Row.InnerText)));
    }

    public static IEnumerable<OpenXmlElement> PrepareRemoval(Wp.Table table, HashSet<int> removed)
    {
        // Keep surviving vertical merges aligned even if their original first row is removed.
        // Restart with the first surviving cell's own content and never copy the removed contents.
        var retainedStarts = new HashSet<(int Column, int Span)>();
        var original = ReadRows(table);
        foreach (var row in TemplateFieldScanner.BuildTableRows(original.Select(item => item.Row)))
        {
            var retained = !removed.Contains(row.RowIndex);
            var nextStarts = new HashSet<(int Column, int Span)>();
            foreach (var cell in row.Cells)
            {
                var merge = cell.Cell.TableCellProperties?.VerticalMerge;
                if (merge is null) continue;
                var key = (cell.ColumnStart, cell.ColumnSpan);
                if (merge.Val?.Value == Wp.MergedCellValues.Restart)
                {
                    if (retained) nextStarts.Add(key);
                    continue;
                }
                if (retained && !retainedStarts.Contains(key)) merge.Val = Wp.MergedCellValues.Restart;
                if (retained || retainedStarts.Contains(key)) nextStarts.Add(key);
            }
            retainedStarts = nextStarts;
        }

        // Keep the original wrapper and its properties when any of its rows survive.
        return original.Select((item, index) => (item.Container, item.Row, Remove: removed.Contains(index)))
            .GroupBy(item => item.Container)
            .SelectMany(group => group.All(item => item.Remove)
                ? [group.Key]
                : group.Where(item => item.Remove).Select(item => (OpenXmlElement)item.Row));
    }
}
