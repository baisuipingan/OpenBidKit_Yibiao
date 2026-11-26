using System.Text.Json;
using System.Text.Json.Serialization;
using DocumentFormat.OpenXml;
using DocumentFormat.OpenXml.Packaging;
using Yibiao.OpenXmlHelper.BlindCheck.Fix;
using Yibiao.OpenXmlHelper.Ooxml;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace Yibiao.OpenXmlHelper.Jobs;

sealed class EditBusinessTemplateRequest
{
    public string Input { get; set; } = "";
    public string Output { get; set; } = "";
    public List<TemplateChapterRange> Chapters { get; set; } = [];
    public List<BusinessParagraphEdit> Edits { get; set; } = [];
}

sealed class BusinessParagraphEdit
{
    [JsonPropertyName("chapter_id")]
    public string ChapterId { get; set; } = "";
    public int? Block { get; set; }
    public string Op { get; set; } = "";
    public string Text { get; set; } = "";
}

static class EditBusinessTemplateAction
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
                var operations = ValidateOperations(request.Edits, chapters, blocks, headings, ProtectedRanges(blocks));
                foreach (var (block, edit) in operations)
                {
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
                    operations.TryGetValue(index, out var edit);
                    sizes[index + 1] = sizes[index] + (edit?.Op switch { "insert_after" => 2, "delete" => 0, _ => 1 });
                }
                foreach (var chapter in request.Chapters)
                {
                    var start = sizes[chapter.StartBlock];
                    var end = sizes[chapter.EndBlock];
                    if (end <= start) throw new InvalidOperationException($"不能清空商务章节：{chapter.Title}");
                    chapter.StartBlock = start;
                    chapter.EndBlock = end;
                }
                main.Save();
            }

            var check = FixValidation.Compare(input, output);
            if (!check.Checked) return JobResult.Fail(check.SkippedReason);
            if (check.NewErrors.Count > 0)
                return JobResult.Fail($"商务底稿调整引入 Word 格式错误：{string.Join("；", check.NewErrors.Take(3))}");
            File.WriteAllText(Path.Combine(job, ResultFile),
                JsonSerializer.Serialize(new { chapters = request.Chapters }, JsonOptions.Signal));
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

    static SortedDictionary<int, BusinessParagraphEdit> ValidateOperations(
        List<BusinessParagraphEdit> edits, Dictionary<string, TemplateChapterRange> chapters,
        OpenXmlElement[] blocks, HashSet<int> headings, HashSet<int> protectedRanges)
    {
        var operations = new SortedDictionary<int, BusinessParagraphEdit>();
        foreach (var edit in edits)
        {
            if (!chapters.TryGetValue(edit.ChapterId, out var chapter) || chapter.RulePage == true ||
                edit.Block is not int block || block < chapter.StartBlock || block >= chapter.EndBlock ||
                edit.Op is not ("insert_after" or "replace" or "delete") || !operations.TryAdd(block, edit))
                throw new InvalidOperationException("商务底稿调整引用了受保护、越界或重复的段落");
            if (protectedRanges.Contains(block) || blocks[block] is not Wp.Paragraph paragraph ||
                !IsEditable(paragraph, edit.Op == "insert_after" && headings.Contains(block)))
                throw new InvalidOperationException($"商务底稿第 {block} 块包含字段、书签或其他特殊内容");
            if (edit.Op != "insert_after" && (headings.Contains(block) || block == chapter.StartBlock && chapter.Heading is not false))
                throw new InvalidOperationException($"商务底稿第 {block} 块是章节标题");
            if (edit.Op != "delete" && (string.IsNullOrWhiteSpace(edit.Text) || edit.Text.Length > 2000 ||
                edit.Text.Any(char.IsControl) || edit.Text.Contains("{{YBPAGE", StringComparison.OrdinalIgnoreCase)))
                throw new InvalidOperationException("新增或替换段落应是 1 至 2000 字的单段文字");
        }
        return operations;
    }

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
