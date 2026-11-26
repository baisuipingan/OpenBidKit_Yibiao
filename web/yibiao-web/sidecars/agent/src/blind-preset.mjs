const { default: extraction } = await import('../desktop/blindCheckPresetExtraction.cjs')
  .catch((error) => {
    if (error.code !== 'ERR_MODULE_NOT_FOUND') throw error;
    return import('../../../../client/electron/services/blindCheckPresetExtraction.cjs');
  });

export function prepareBlindPreset(markdown) {
  const excerpts = extraction.locateFormatExcerpts(markdown);
  if (!excerpts.text) return null;
  const [system, user] = extraction.buildExtractionMessages(excerpts.text);
  return { system: system.content, prompt: user.content };
}

export function finishBlindPreset(markdown, parsed) {
  const normalized = extraction.normalizeExtraction(parsed, markdown);
  const fieldCount = Object.keys(normalized.fields).length;
  const { profile, unspecified } = extraction.buildExtractedProfile(normalized);
  const omissions = extraction.findOmissions(extraction.locateFormatExcerpts(markdown).text, normalized);
  return {
    profile,
    source: { ...normalized, unspecified, omissions },
    stats: {
      fieldCount,
      unverified: Object.values(normalized.fields).filter((item) => !item.verified).length,
      omissions: omissions.length,
      fewFields: fieldCount < 3,
    },
  };
}
