import React, { useState } from 'react';
import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  BarElement,
  Title,
  Tooltip,
  Legend,
  Filler,
} from 'chart.js';
import { Line, Bar } from 'react-chartjs-2';
import { 
  LineChart, 
  BarChart3, 
  Activity, 
  TrendingUp, 
  Download, 
  Layers 
} from 'lucide-react';
import { exportTelemetry } from '../api';

ChartJS.register(
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  BarElement,
  Title,
  Tooltip,
  Legend,
  Filler
);

export default function TelemetryChart({
  historyData,
  deviceId,
  tenantId = '',
  tempUnit,
  limit,
  setLimit,
  resolution = 'raw',
  setResolution,
  isCompareMode = false,
  secondDeviceHistory = [],
  secondDeviceId = '',
}) {
  const [showTemp, setShowTemp] = useState(true);
  const [showHum, setShowHum] = useState(true);
  const [chartType, setChartType] = useState(() => {
    return localStorage.getItem('iot_chart_type') || 'line';
  });
  const [isExporting, setIsExporting] = useState(false);

  const handleSetChartType = (type) => {
    setChartType(type);
    try {
      localStorage.setItem('iot_chart_type', type);
    } catch (_) {}
  };

  const handleExport = async (format) => {
    if (!deviceId) return;
    setIsExporting(true);
    try {
      await exportTelemetry(deviceId, format, tenantId);
    } catch (e) {
      alert(`Export failed: ${e.message}`);
    } finally {
      setIsExporting(false);
    }
  };

  const isDark = false;

  const labels = historyData.map((item) => {
    const d = new Date(item.time);
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  });

  const getTemperature = (item) => {
    const raw = item?.payload?.temperature_c ?? item?.payload?.temperature;
    if (raw === undefined || raw === null || isNaN(raw)) return null;
    return tempUnit === 'F' ? parseFloat((raw * 9 / 5 + 32).toFixed(1)) : parseFloat(raw.toFixed(1));
  };

  const getHumidity = (item) => {
    const raw = item?.payload?.humidity_pct ?? item?.payload?.humidity;
    if (raw === undefined || raw === null || isNaN(raw)) return null;
    return parseFloat(raw.toFixed(1));
  };

  const tempValues = historyData.map(getTemperature);
  const humValues = historyData.map(getHumidity);

  const tempValues2 = secondDeviceHistory.map(getTemperature);
  const humValues2 = secondDeviceHistory.map(getHumidity);

  const isStepped = chartType === 'stepped';
  const isArea = chartType === 'area';
  const isBar = chartType === 'bar';
  const tension = isStepped ? 0 : 0.35;
  const fill = isArea || chartType === 'line';

  const datasets = [];

  if (isCompareMode) {
    if (showTemp) {
      datasets.push({
        label: `${deviceId} Temp (°${tempUnit})`,
        data: tempValues,
        borderColor: '#ea580c',
        backgroundColor: isBar ? '#ea580c' : 'rgba(234, 88, 12, 0.15)',
        yAxisID: 'yTemp',
        tension,
        stepped: isStepped ? 'after' : false,
        fill: isArea,
        borderRadius: isBar ? 4 : 0,
        borderWidth: 2,
        pointRadius: isBar ? 0 : 2,
        pointHoverRadius: 5,
      });
      datasets.push({
        label: `${secondDeviceId} Temp (°${tempUnit})`,
        data: tempValues2,
        borderColor: '#f59e0b',
        backgroundColor: isBar ? '#f59e0b' : 'rgba(245, 158, 11, 0.15)',
        yAxisID: 'yTemp',
        tension,
        stepped: isStepped ? 'after' : false,
        fill: isArea,
        borderRadius: isBar ? 4 : 0,
        borderWidth: 2,
        borderDash: isBar ? [] : [5, 5],
        pointRadius: isBar ? 0 : 2,
        pointHoverRadius: 5,
      });
    }

    if (showHum) {
      datasets.push({
        label: `${deviceId} Humidity (%)`,
        data: humValues,
        borderColor: '#0891b2',
        backgroundColor: isBar ? '#0891b2' : 'rgba(8, 145, 178, 0.15)',
        yAxisID: 'yHum',
        tension,
        stepped: isStepped ? 'after' : false,
        fill: isArea,
        borderRadius: isBar ? 4 : 0,
        borderWidth: 2,
        pointRadius: isBar ? 0 : 2,
        pointHoverRadius: 5,
      });
      datasets.push({
        label: `${secondDeviceId} Humidity (%)`,
        data: humValues2,
        borderColor: '#2563eb',
        backgroundColor: isBar ? '#2563eb' : 'rgba(37, 99, 235, 0.15)',
        yAxisID: 'yHum',
        tension,
        stepped: isStepped ? 'after' : false,
        fill: isArea,
        borderRadius: isBar ? 4 : 0,
        borderWidth: 2,
        borderDash: isBar ? [] : [5, 5],
        pointRadius: isBar ? 0 : 2,
        pointHoverRadius: 5,
      });
    }
  } else {
    if (showTemp) {
      datasets.push({
        label: `Temperature (°${tempUnit})`,
        data: tempValues,
        borderColor: '#f97316',
        backgroundColor: (context) => {
          if (isBar) return '#f97316';
          const ctx = context.chart?.ctx;
          if (!ctx) return 'rgba(249, 115, 22, 0.15)';
          const gradient = ctx.createLinearGradient(0, 0, 0, 300);
          const topAlpha = isArea ? 0.35 : 0.15;
          gradient.addColorStop(0, `rgba(249, 115, 22, ${topAlpha})`);
          gradient.addColorStop(1, 'rgba(249, 115, 22, 0.0)');
          return gradient;
        },
        fill,
        yAxisID: 'yTemp',
        tension,
        stepped: isStepped ? 'after' : false,
        borderWidth: 2.5,
        borderRadius: isBar ? 4 : 0,
        pointRadius: isBar || historyData.length > 50 ? 0 : 3,
        pointHoverRadius: 6,
        pointBackgroundColor: '#f97316',
      });
    }

    if (showHum) {
      datasets.push({
        label: 'Humidity (% RH)',
        data: humValues,
        borderColor: '#06b6d4',
        backgroundColor: (context) => {
          if (isBar) return '#06b6d4';
          const ctx = context.chart?.ctx;
          if (!ctx) return 'rgba(6, 182, 212, 0.15)';
          const gradient = ctx.createLinearGradient(0, 0, 0, 300);
          const topAlpha = isArea ? 0.30 : 0.12;
          gradient.addColorStop(0, `rgba(6, 182, 212, ${topAlpha})`);
          gradient.addColorStop(1, 'rgba(6, 182, 212, 0.0)');
          return gradient;
        },
        fill,
        yAxisID: 'yHum',
        tension,
        stepped: isStepped ? 'after' : false,
        borderWidth: 2.5,
        borderRadius: isBar ? 4 : 0,
        pointRadius: isBar || historyData.length > 50 ? 0 : 3,
        pointHoverRadius: 6,
        pointBackgroundColor: '#06b6d4',
      });
    }
  }

  const chartData = {
    labels: labels.length > 0 ? labels : ['Waiting for telemetry...'],
    datasets: datasets.length > 0 ? datasets : [{ label: 'No Data', data: [0] }],
  };

  const gridColor = isDark ? '#1e293b' : '#f1f5f9';
  const textColor = isDark ? '#94a3b8' : '#64748b';

  const options = {
    responsive: true,
    maintainAspectRatio: false,
    interaction: {
      mode: 'index',
      intersect: false,
    },
    plugins: {
      legend: {
        position: 'top',
        labels: {
          color: textColor,
          boxWidth: 12,
          padding: 15,
          font: { family: 'Inter', size: 12 },
        },
      },
      tooltip: {
        backgroundColor: isDark ? '#0f172a' : '#ffffff',
        borderColor: isDark ? '#334155' : '#cbd5e1',
        borderWidth: 1,
        titleColor: isDark ? '#e2e8f0' : '#0f172a',
        bodyColor: isDark ? '#cbd5e1' : '#334155',
        padding: 12,
        bodyFont: { family: 'JetBrains Mono', size: 12 },
        titleFont: { family: 'Inter', size: 13, weight: 'bold' },
        boxShadow: '0 4px 6px -1px rgb(0 0 0 / 0.1)',
        callbacks: {
          label: function (context) {
            let label = context.dataset.label || '';
            if (label) label += ': ';
            if (context.parsed.y !== null) {
              label += context.parsed.y;
            }
            return label;
          },
        },
      },
    },
    scales: {
      x: {
        grid: { color: gridColor },
        ticks: {
          color: textColor,
          maxRotation: 0,
          font: { family: 'JetBrains Mono', size: 10 },
          maxTicksLimit: 8,
        },
      },
      yTemp: {
        type: 'linear',
        display: showTemp,
        position: 'left',
        title: {
          display: true,
          text: `Temperature (°${tempUnit})`,
          color: '#ea580c',
          font: { family: 'Inter', size: 11, weight: 'bold' },
        },
        grid: { color: gridColor },
        ticks: {
          color: textColor,
          font: { family: 'JetBrains Mono', size: 11 },
        },
      },
      yHum: {
        type: 'linear',
        display: showHum,
        position: 'right',
        min: 0,
        max: 100,
        title: {
          display: true,
          text: 'Humidity (% RH)',
          color: '#0891b2',
          font: { family: 'Inter', size: 11, weight: 'bold' },
        },
        grid: {
          drawOnChartArea: false,
        },
        ticks: {
          color: textColor,
          font: { family: 'JetBrains Mono', size: 11 },
        },
      },
    },
  };

  return (
    <div className="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 shadow-sm dark:shadow-xl transition-colors duration-200">
      {/* Chart Header & Controls */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 mb-5">
        <div className="flex items-center gap-2.5">
          <div className="p-2 rounded-xl bg-emerald-50 dark:bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-200 dark:border-emerald-500/20">
            <LineChart className="w-5 h-5" />
          </div>
          <div>
            <h3 className="text-base font-bold text-slate-900 dark:text-white">
              {isCompareMode ? 'Multi-Device Telemetry Comparison' : `Historical Telemetry: ${deviceId || 'Device'}`}
            </h3>
            <p className="text-xs text-slate-500 dark:text-slate-400">
              TimescaleDB Hypertable Series • 5s Ingestion Cadence
            </p>
          </div>
        </div>

        {/* Filters and series toggles */}
        <div className="flex flex-wrap items-center gap-2.5 text-xs">
          {/* Chart Visualization Type Selector */}
          <div className="flex items-center gap-1 bg-slate-100 dark:bg-slate-800/80 rounded-lg p-1 border border-slate-200 dark:border-slate-700/60" title="Chart Visualization Type">
            {[
              { id: 'line', label: 'Line', icon: LineChart },
              { id: 'area', label: 'Area', icon: TrendingUp },
              { id: 'stepped', label: 'Stepped', icon: Activity },
              { id: 'bar', label: 'Bar', icon: BarChart3 },
            ].map((type) => {
              const TypeIcon = type.icon;
              const isActive = chartType === type.id;
              return (
                <button
                  key={type.id}
                  onClick={() => handleSetChartType(type.id)}
                  className={`px-2 py-1 rounded transition text-xs font-semibold flex items-center gap-1 cursor-pointer ${
                    isActive
                      ? 'bg-emerald-500 text-slate-950 font-bold shadow-xs'
                      : 'text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white'
                  }`}
                  title={`${type.label} Chart Mode`}
                >
                  <TypeIcon className="w-3.5 h-3.5" />
                  <span>{type.label}</span>
                </button>
              );
            })}
          </div>

          {/* Toggles */}
          <div className="flex items-center gap-1.5 bg-slate-100 dark:bg-slate-800/80 rounded-lg p-1 border border-slate-200 dark:border-slate-700/60">
            <button
              onClick={() => setShowTemp(!showTemp)}
              className={`px-2.5 py-1 rounded font-medium flex items-center gap-1.5 transition ${
                showTemp
                  ? 'bg-amber-100 text-amber-800 border border-amber-300 dark:bg-amber-500/20 dark:text-amber-300 dark:border-amber-500/30'
                  : 'text-slate-400'
              }`}
            >
              <span className="w-2 h-2 rounded-full bg-amber-500" />
              Temp
            </button>
            <button
              onClick={() => setShowHum(!showHum)}
              className={`px-2.5 py-1 rounded font-medium flex items-center gap-1.5 transition ${
                showHum
                  ? 'bg-cyan-100 text-cyan-800 border border-cyan-300 dark:bg-cyan-500/20 dark:text-cyan-300 dark:border-cyan-500/30'
                  : 'text-slate-400'
              }`}
            >
              <span className="w-2 h-2 rounded-full bg-cyan-500" />
              Humidity
            </button>
          </div>

          {/* Continuous Aggregates Downsampling (TimescaleDB Rollups) */}
          {setResolution && (
            <div className="flex items-center gap-1 bg-slate-100 dark:bg-slate-800/80 rounded-lg p-1 border border-slate-200 dark:border-slate-700/60 font-mono" title="TimescaleDB Continuous Aggregate Rollup">
              <span className="text-[10px] text-slate-400 px-1 font-sans font-bold flex items-center gap-1">
                <Layers className="w-3 h-3 text-indigo-500" />
                Rollup:
              </span>
              {[
                { id: 'raw', label: 'Raw' },
                { id: '1m', label: '1m' },
                { id: '5m', label: '5m' },
                { id: '1h', label: '1h' },
              ].map((res) => (
                <button
                  key={res.id}
                  onClick={() => setResolution(res.id)}
                  className={`px-2 py-1 rounded transition text-xs ${
                    resolution === res.id
                      ? 'bg-indigo-600 text-white font-bold'
                      : 'text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white'
                  }`}
                >
                  {res.label}
                </button>
              ))}
            </div>
          )}

          {/* Sample count limit */}
          <div className="flex items-center gap-1 bg-slate-100 dark:bg-slate-800/80 rounded-lg p-1 border border-slate-200 dark:border-slate-700/60 font-mono">
            {[10, 20, 50, 100].map((num) => (
              <button
                key={num}
                onClick={() => setLimit(num)}
                className={`px-2 py-1 rounded transition text-xs ${
                  limit === num
                    ? 'bg-emerald-500 text-slate-950 font-bold'
                    : 'text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white'
                }`}
              >
                {num} pts
              </button>
            ))}
          </div>

          {/* Data Export (CSV / JSON) */}
          <div className="flex items-center gap-1 bg-slate-100 dark:bg-slate-800/80 rounded-lg p-1 border border-slate-200 dark:border-slate-700/60">
            <button
              onClick={() => handleExport('csv')}
              disabled={isExporting || historyData.length === 0}
              className="px-2.5 py-1 rounded text-xs font-semibold text-slate-700 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-slate-700 transition flex items-center gap-1 disabled:opacity-50 cursor-pointer"
              title="Export historical telemetry as CSV"
            >
              <Download className="w-3 h-3 text-emerald-600" />
              <span>CSV</span>
            </button>
            <button
              onClick={() => handleExport('json')}
              disabled={isExporting || historyData.length === 0}
              className="px-2.5 py-1 rounded text-xs font-semibold text-slate-700 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-slate-700 transition flex items-center gap-1 disabled:opacity-50 cursor-pointer"
              title="Export historical telemetry as JSON"
            >
              <Download className="w-3 h-3 text-cyan-600" />
              <span>JSON</span>
            </button>
          </div>
        </div>
      </div>

      {/* Chart Canvas */}
      <div className="h-72 sm:h-80 w-full relative">
        {historyData.length === 0 ? (
          <div className="h-full flex flex-col items-center justify-center text-slate-400 dark:text-slate-500 text-sm">
            <LineChart className="w-10 h-10 mb-2 stroke-1 text-slate-300 dark:text-slate-600" />
            <p className="font-medium text-slate-600 dark:text-slate-400">No telemetry recorded yet in this workspace.</p>
            <p className="text-xs text-slate-400 dark:text-slate-500 mt-1">
              Connect your ESP32 or click "Send Test Packet" to populate telemetry points.
            </p>
          </div>
        ) : chartType === 'bar' ? (
          <Bar data={chartData} options={options} />
        ) : (
          <Line data={chartData} options={options} />
        )}
      </div>
    </div>
  );
}
