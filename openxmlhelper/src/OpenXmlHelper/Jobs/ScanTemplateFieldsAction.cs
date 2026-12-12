using System.Text;
using System.Text.Json;
using System.Text.RegularExpressions;
using DocumentFormat.OpenXml.Packaging;
using Wp = DocumentFormat.OpenXml.Wordprocessing;

namespace MiloBid.OpenXmlHelper.Jobs;

/// <summary>扫描内部投标模板，把待填候选和带定位号的模版正文写入任务目录，供模板 Agent 分类和补充位置。</summary>
static class ScanTemplateFieldsAction
{
    public const string Name = "scan-template-fields";
    public const string OutputFileName = "template-field-candidates.json";
    // 只列出独立的编号。分类时再区分招标文件的格式编号与投标正文需保留的编号。
    static readonly Regex FormNumber = new(
        @"^(?:附件|附表|格式|表单(?:编号)?)[：: \t　]*(?:[0-9０-９]{1,4}|[一二三四五六七八九十]{1,4})[：:。.．、]?$",
        RegexOptions.CultureInvariant);

    public static JobResult Execute(string workspace, string jobId)
    {
        if (!TryReadRequest(workspace, jobId, out var request, out var error))
        {
            return JobResult.Fail(error);
        }

        try
        {
            var inputPath = WordWorkspace.ResolveWorkspacePath(workspace, request.Input);
            if (!File.Exists(inputPath)) return JobResult.Fail("投标模版源文件不存在");
            var chapterRanges = TemplateChapterRanges.Read(inputPath);
            using var document = WordprocessingDocument.Open(inputPath, false);
            var payload = TemplateFieldScanner.Scan(document, chapterRanges);
            if (request.RuleTablePositions)
            {
                payload.RuleTablePositions = GetRuleTablePositions(payload);
            }
            if (request.FormatTextCandidates)
            {
                payload.FormatTextCandidates = GetFormatTextCandidates(payload);
            }
            var jobDirectory = JobFolder.GetJobDirectory(workspace, jobId);
            File.WriteAllText(
                Path.Combine(jobDirectory, OutputFileName),
                JsonSerializer.Serialize(payload, JsonOptions.Signal) + "\n",
                new UTF8Encoding(false));
            // 带定位号的模版正文，供 Agent 通读后补充规则没有识别的位置。
            File.WriteAllText(
                Path.Combine(jobDirectory, TemplateTextRenderer.FileName),
                TemplateTextRenderer.Render(payload),
                new UTF8Encoding(false));
            return JobResult.Success(Name, OutputFileName, payload.Candidates.Count);
        }
        catch (Exception exception) when (exception is UnauthorizedAccessException or IOException)
        {
            return WordWorkspace.FileAccessFailure(workspace, request.Input);
        }
        catch (Exception exception)
        {
            return JobResult.Fail(exception.Message);
        }
    }

    static List<TemplateFormatTextCandidate> GetFormatTextCandidates(TemplateFieldCandidateFile scan)
    {
        var headings = scan.Chapters.Select(chapter => TemplateHeadings.FindDefault(scan, chapter, []))
            .OfType<TemplateParagraphEntry>().ToHashSet();
        var candidates = new List<TemplateFormatTextCandidate>();
        foreach (var entry in scan.Paragraphs.Where(entry => entry.Chapter is { RulePage: not true } &&
            TemplatePositionResolver.IsTablePosition(entry) && !headings.Contains(entry)))
        {
            var boundaries = entry.BreakOffsets.Append(entry.Text.Length);
            var start = 0;
            foreach (var end in boundaries)
            {
                var line = entry.Text[start..end].Trim();
                start = end;
                if (FormNumber.IsMatch(line) && entry.Text.IndexOf(line, StringComparison.Ordinal) == entry.Text.LastIndexOf(line, StringComparison.Ordinal))
                {
                    candidates.Add(new(entry.Locator, line, TemplateTextRenderer.Show(entry.Text)));
                }
            }
        }
        return candidates;
    }

    static List<TemplateRuleTablePosition> GetRuleTablePositions(TemplateFieldCandidateFile scan)
    {
        var headings = scan.Chapters.Where(chapter => chapter.RulePage == true)
            .Select(chapter => TemplateHeadings.FindDefault(scan, chapter, []))
            .OfType<TemplateParagraphEntry>().ToHashSet();
        var idsByParagraph = scan.Candidates
            .Where(candidate => candidate.Target is Wp.Paragraph)
            .ToLookup(candidate => (Wp.Paragraph)candidate.Target!, candidate => candidate.CandidateId);
        return scan.Paragraphs
            .Where(entry => entry.Chapter?.RulePage == true && TemplatePositionResolver.IsTablePosition(entry))
            .Select(entry => new TemplateRuleTablePosition(entry.Locator, entry.Chapter!.Id!,
                entry.Text, headings.Contains(entry), idsByParagraph[entry.Paragraph].ToList()))
            .ToList();
    }

    static bool TryReadRequest(string workspace, string jobId, out ScanTemplateFieldsRequest request, out string error)
    {
        request = new ScanTemplateFieldsRequest();
        error = "";
        try
        {
            var path = Path.Combine(JobFolder.GetJobDirectory(workspace, jobId), JobFolder.RequestFileName);
            var parsed = JsonSerializer.Deserialize<ScanTemplateFieldsRequest>(File.ReadAllText(path, Encoding.UTF8), JsonOptions.File);
            if (parsed is null || string.IsNullOrWhiteSpace(parsed.Input))
            {
                error = "request.json 缺少 input";
                return false;
            }
            request = parsed;
            request.Input = request.Input.Trim();
            return true;
        }
        catch (Exception exception)
        {
            error = $"无法读取 request.json：{exception.Message}";
            return false;
        }
    }
}
