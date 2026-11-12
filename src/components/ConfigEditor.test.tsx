import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { DataSourceSettings } from '@grafana/data';

import { ConfigEditor } from './ConfigEditor';
import { SolarNetworkDataSourceOptions, SolarNetworkSecureJsonData } from '../types';

type Settings = DataSourceSettings<SolarNetworkDataSourceOptions, SolarNetworkSecureJsonData>;

function settings(jsonData: Partial<SolarNetworkDataSourceOptions>): Settings {
  return {
    jsonData: jsonData as SolarNetworkDataSourceOptions,
    secureJsonFields: {},
    secureJsonData: {},
  } as Settings;
}

function proxyInput(): HTMLInputElement {
  return screen.getByRole('combobox');
}

describe('ConfigEditor proxy', () => {
  beforeAll(() => {
    // the option list is virtualized, so it needs a size to render any options
    Object.defineProperty(Element.prototype, 'getBoundingClientRect', {
      value: jest.fn(() => ({ width: 120, height: 120, top: 0, left: 0, bottom: 0, right: 0 })),
    });
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { value: 120 });
    Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { value: 120 });
    // the combobox measures its option labels with a canvas, which jsdom does not implement
    Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {
      value: jest.fn(() => ({ measureText: (text: string) => ({ width: text.length * 8 }) })),
    });
    // the option list watches its scroll position with an IntersectionObserver, also missing from jsdom
    Object.defineProperty(global, 'IntersectionObserver', {
      value: jest.fn(() => ({ observe: jest.fn(), unobserve: jest.fn(), disconnect: jest.fn() })),
    });
  });

  it('shows the default proxy when none is configured', () => {
    render(<ConfigEditor options={settings({})} onOptionsChange={jest.fn()} />);
    expect(proxyInput()).toHaveValue('10m cache');
  });

  it('shows "No proxy" for an empty proxy setting', () => {
    render(<ConfigEditor options={settings({ proxy: '' })} onOptionsChange={jest.fn()} />);
    expect(proxyInput()).toHaveValue('No proxy');
  });

  it('shows a custom proxy URL', () => {
    render(
      <ConfigEditor options={settings({ proxy: 'http://solarnode.local/unfiltered' })} onOptionsChange={jest.fn()} />
    );
    expect(proxyInput()).toHaveValue('http://solarnode.local/unfiltered');
  });

  it('saves an empty proxy setting when "No proxy" is chosen', async () => {
    const onOptionsChange = jest.fn();
    render(<ConfigEditor options={settings({})} onOptionsChange={onOptionsChange} />);

    fireEvent.click(proxyInput());
    fireEvent.click(await screen.findByRole('option', { name: 'No proxy' }));

    expect(onOptionsChange).toHaveBeenCalledTimes(1);
    expect(onOptionsChange.mock.calls[0][0].jsonData.proxy).toBe('');
  });

  it('saves the proxy URL when a caching proxy is chosen', async () => {
    const onOptionsChange = jest.fn();
    render(<ConfigEditor options={settings({ proxy: '' })} onOptionsChange={onOptionsChange} />);

    fireEvent.click(proxyInput());
    fireEvent.click(await screen.findByRole('option', { name: '1m cache' }));

    expect(onOptionsChange).toHaveBeenCalledTimes(1);
    expect(onOptionsChange.mock.calls[0][0].jsonData.proxy).toBe('https://query.solarnetwork.net/1m');
  });
});
