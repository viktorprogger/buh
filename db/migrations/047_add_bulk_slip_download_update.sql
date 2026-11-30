INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES (
    '00000000-0000-0000-0000-000000000048',
    'Преузимање уплатница за више предузетника',
    '<p>Уплатнице сада можете да преузмете одједном за више предузетника. Изаберите предузетнике на листи и одаберите „Преузми текуће“ или „Преузми аконтације“.</p>',
    'Download payment slips for multiple entrepreneurs',
    '<p>You can now download payment slips at once for several entrepreneurs. Select the entrepreneurs in the list and choose “Download current” or “Download advances”.</p>',
    'Скачивание платёжных документов для нескольких предпринимателей',
    '<p>Теперь можно скачать платёжные документы сразу для нескольких предпринимателей. Выберите предпринимателей в списке и нажмите «Скачать текущие» или «Скачать авансовые».</p>',
    '2026-11-30T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
