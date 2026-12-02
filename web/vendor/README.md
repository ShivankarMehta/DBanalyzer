# Dashboard browser libraries

- `echarts.min.js` is the Apache ECharts 6.1.0 distribution from the `echarts@6.1.0` npm package. The Apache 2.0 license and notice are included.
- `tabulator.min.js` and `tabulator_midnight.min.css` are the Tabulator 6.7.1 distribution files from the `tabulator-tables@6.7.1` npm package. The MIT license is included.

The Go executable embeds these files. The dashboard loads them on its first refresh. To update a library, unpack the pinned package's relevant distribution and license files, then rerun the dashboard browser checks.
