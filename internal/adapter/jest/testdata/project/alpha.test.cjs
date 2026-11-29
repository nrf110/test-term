describe('math [suite]', () => {
  test('adds + exactly?', () => expect(4).toBe(4));
});

test('can cancel', async () => {
  if (process.env.TEST_TERM_JEST_CANCEL === '1') {
    await new Promise(resolve => setTimeout(resolve, 30000));
  }
}, 35000);
