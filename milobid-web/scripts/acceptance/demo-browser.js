async page => {
  await page.setViewportSize({width: 1490,height: 940});
  const project = page.locator('.project-switcher-trigger');
  const bid = () => page.getByRole('button', {name:/^投标文件 根据/});
  const clean = async () => {
    await page.getByRole('region',{name:'主内容'}).waitFor();
    if (await bid().isVisible()) await bid().click();
  };
  const names = [];
  for (const [type, chapter, content, file, documentType] of [
    ['整本投标','现场巡检方案','每日两次','full','投标文件'],
    ['商务标','商务承诺书','合成验收供应商甲','business','商务标'],
    ['技术标','现场巡检方案','每日两次','technical','技术方案'],
  ]) {
    const name = '演示项目 · ' + type + '（合成）';
    if ((await project.innerText()).trim() !== name) {
      await project.click();
      const reloaded = page.waitForNavigation({waitUntil:'domcontentloaded'});
      await page.locator('.project-list .project-item-name').getByText(name, {exact:true}).click();
      await reloaded;
      await project.getByText(name, {exact:true}).waitFor();
    }
    await clean();
    if (type !== '商务标') await page.getByRole('button',{name: new RegExp(chapter)}).first().click();
    await page.getByText(content,{exact:false}).first().waitFor({timeout:10000});
    if (type === '整本投标') {
      await page.getByRole('button',{name:/商务承诺书/}).first().click();
      await page.getByText('合成验收供应商甲',{exact:false}).first().waitFor({timeout:10000});
    }
    const button = page.getByRole('button',{name:'导出 Word',exact:true});
    await button.waitFor();
    await page.screenshot({path:'output/playwright/' + file + '.png'});
    const download = page.waitForEvent('download',{timeout:60000});
    await button.click();
    const saved = await download;
    const filename = saved.suggestedFilename();
    if (!new RegExp('^合成验收园区巡检项目_' + documentType + '_[0-9]{8}_[0-9]{4}\\.docx$').test(filename)) {
      throw new Error('unexpected name for ' + type + ': ' + filename);
    }
    names.push(filename);
    await saved.saveAs('output/playwright/' + file + '.docx');
    const done = page.getByRole('button',{name:'知道了',exact:true});
    await done.click();
  }
  return { result: 'PASS 3 demo projects: automatic preview, type-specific Word names', names };
}
