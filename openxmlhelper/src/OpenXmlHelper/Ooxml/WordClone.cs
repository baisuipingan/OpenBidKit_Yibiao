using DocumentFormat.OpenXml;

namespace MiloBid.OpenXmlHelper.Ooxml;

static class WordClone
{
    const string Word2010Namespace = "http://schemas.microsoft.com/office/word/2010/wordml";

    // Word assigns fresh identities to cloned paragraphs instead of reusing source identities.
    public static void ClearParagraphIds(OpenXmlElement clone)
    {
        foreach (var element in clone.Descendants().Prepend(clone))
        {
            element.RemoveAttribute("paraId", Word2010Namespace);
            element.RemoveAttribute("textId", Word2010Namespace);
        }
    }
}
