describe('math [suite]', () => {
  test('adds + exactly?', () => {
    console.log('jest captured output');
    expect(1 + 2).toBe(3);
  });
  test('adds + exactly? suffix', () => expect(1 + 1).toBe(2));
  describe('nested:: group', () => {
    test('fails on purpose', () => expect({actual: 1}).toEqual({actual: 2}));
    test.skip('is skipped', () => {});
    test.todo('is pending');
    test.each([[2], [3]])('table value %i', value => expect(value).toBeGreaterThan(0));
  });
});
