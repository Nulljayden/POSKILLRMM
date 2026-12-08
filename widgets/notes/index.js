export default {
  type: 'notes',
  name: 'Notes',
  icon: '📝',
  description: 'Text with simple formatting: **bold**, *italic*, `code`, [links](https://…), # headings and - lists.',
  defaultSize: { w: 4, h: 3 },
  schema: [
    { key: 'text', label: 'Text', type: 'textarea', rows: 10 },
    { key: 'align', label: 'Alignment', type: 'select', default: 'left', options: [['left', 'Left'], ['center', 'Center']] },
    { key: 'size', label: 'Text size', type: 'select', default: 'md', options: [['sm', 'Small'], ['md', 'Normal'], ['lg', 'Large'], ['xl', 'Huge']] },
  ],
};
