// force timezone to UTC to allow tests to work regardless of local timezone
// generally used by snapshots, but can affect specific tests
process.env.TZ = 'UTC';

const { grafanaESModules, nodeModulesToTransform } = require('./.config/jest/utils');

module.exports = {
  // Jest configuration provided by Grafana scaffolding
  ...require('./.config/jest.config'),
  // solarnetwork-api-core and the d3 modules it uses only ship ES modules, so Jest has to transform them
  transformIgnorePatterns: [
    nodeModulesToTransform([...grafanaESModules, 'solarnetwork-api-core', 'd3-[a-z-]+', 'internmap']),
  ],
};
