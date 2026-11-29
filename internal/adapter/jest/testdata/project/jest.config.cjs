module.exports = {
  projects: [
    {displayName: 'alpha', rootDir: __dirname, testMatch: ['<rootDir>/shared.test.cjs', '<rootDir>/alpha.test.cjs', '<rootDir>/broken.test.cjs']},
    {displayName: 'beta', rootDir: __dirname, testMatch: ['<rootDir>/shared.test.cjs']},
  ],
};
