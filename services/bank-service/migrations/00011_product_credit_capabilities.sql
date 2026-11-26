-- +goose Up
ALTER TABLE products
    ADD COLUMN financing_modes text[],
    ADD COLUMN security_kinds text[],
    ADD CONSTRAINT products_financing_modes_check CHECK (
        financing_modes IS NULL OR (
            cardinality(financing_modes) > 0
            AND array_ndims(financing_modes) = 1
            AND financing_modes <@ ARRAY['SINGLE', 'NON_REVOLVING_LINE']::text[]
            AND array_position(financing_modes, NULL) IS NULL
        )
    ),
    ADD CONSTRAINT products_security_kinds_check CHECK (
        security_kinds IS NULL OR (
            (cardinality(security_kinds) = 0 OR array_ndims(security_kinds) = 1)
            AND security_kinds <@ ARRAY['GUARANTEE', 'COLLATERAL']::text[]
            AND array_position(security_kinds, NULL) IS NULL
        )
    );

COMMENT ON COLUMN products.financing_modes IS 'Режимы финансирования версии продукта; NULL сохраняет прежний разовый продукт.';
COMMENT ON COLUMN products.security_kinds IS 'Доступные виды обеспечения версии продукта; NULL или пустой массив — без обеспечения.';

-- +goose Down
ALTER TABLE products
    DROP COLUMN security_kinds,
    DROP COLUMN financing_modes;
